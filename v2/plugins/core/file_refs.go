package core

// file_refs.go — o lado de ESCRITA dos file_refs. Um domínio: "descobrir quais
// arquivos um trecho de conversa editou, fotografar o hash deles e anexar a foto ao
// registro episódico daquele trecho". O lado de LEITURA (comparar a foto com o disco
// quando a memória volta) mora em turn_recall_file_refs.go e file_refs_evaluate.go.
//
// Por que existe: uma memória diz "a função X faz Y" e o código muda depois. Sem
// um sinal, o recall devolve a memória velha com a mesma confiança da nova. A foto
// (caminho + sha256 no momento da conversa) deixa o recall dizer "este arquivo mudou".
// Só o plugin participa: a chave vive em metadata.file_refs do episódico (merge patch,
// ADR-0035), sem mudança de servidor.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

// fileRef is one file a conversation chunk edited, with the content hash it had when the chunk was persisted.
type fileRef struct {
	Root   string `json:"root"`   // absolute path of the repository root (dir holding .git), or the file's own directory when there is no repository
	Path   string `json:"path"`   // path relative to Root, slash-separated
	SHA256 string `json:"sha256"` // hex sha256 of the file content at persist time
	// UploadRecordID is the root record id of the attachment uploaded for this file (document_upload.go); 0 = not uploaded.
	UploadRecordID int64 `json:"upload_record_id,omitempty"`
}

// fileRefsMetadataKey is the metadata key under which the refs are stored. Verified
// unused by the server and the agents on 2026-12-02, so no other writer collides.
const fileRefsMetadataKey = "file_refs"

// maxFileRefsPerDelta bounds the refs stored per persisted delta. A turn that edits
// more than 50 files is a mass refactor; its memory would be flagged regardless, and the
// metadata column is not a place for an unbounded list.
const maxFileRefsPerDelta = 50

// maxFileRefHashBytes is the largest file hashed, on write and on check. Hashing is
// synchronous inside a hook; 32 MiB is far above any source file and below anything
// that could stall a Stop or UserPromptSubmit hook (sha256 runs at hundreds of MB/s).
const maxFileRefHashBytes = 32 << 20

// editToolPathKeys maps the Claude Code tools that EDIT a file to the input key holding
// the path. Read, Bash, Grep and the rest never appear here: reading a file does not
// make a memory stale, and a Bash command's side effects cannot be attributed to a path.
var editToolPathKeys = map[string]string{
	"Edit":         "file_path",
	"Write":        "file_path",
	"MultiEdit":    "file_path",
	"NotebookEdit": "notebook_path",
}

// collectEditedFilePaths returns the absolute, cleaned, de-duplicated paths the assistant
// edited in these transcript lines, in first-seen order.
//
// Junior Tip [lines that do not parse are skipped, not errors]: readLines emits "" for
// a line above maxTranscriptLineBytes so the cursor stays aligned. Treating that or a
// half-written last line as an error would drop every ref of the delta for one bad line.
func collectEditedFilePaths(transcriptLines []string) []string {
	var editedPaths []string
	seenPaths := map[string]struct{}{}
	for _, rawLine := range transcriptLines {
		var entry transcriptLine
		if json.Unmarshal([]byte(rawLine), &entry) != nil || entry.Type != "assistant" {
			continue
		}
		var contentBlocks []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(entry.Message.Content, &contentBlocks) != nil {
			continue // content is a bare string or absent: no tool_use inside
		}
		for _, block := range contentBlocks {
			pathKey, isEditTool := editToolPathKeys[block.Name]
			if block.Type != "tool_use" || !isEditTool {
				continue
			}
			var toolInput map[string]json.RawMessage
			if json.Unmarshal(block.Input, &toolInput) != nil {
				continue
			}
			var editedPath string
			if json.Unmarshal(toolInput[pathKey], &editedPath) != nil || !filepath.IsAbs(editedPath) {
				continue // a relative path has no anchor: cwd at hook time is not cwd at edit time
			}
			cleanPath := filepath.Clean(editedPath)
			if _, alreadySeen := seenPaths[cleanPath]; alreadySeen {
				continue
			}
			seenPaths[cleanPath] = struct{}{}
			editedPaths = append(editedPaths, cleanPath)
		}
	}
	return editedPaths
}

// findRepositoryRoot walks up from the file's directory looking for an entry named
// ".git" and returns the directory that holds it, or "" when there is none.
//
// Junior Tip [.git may be a FILE]: a git worktree or submodule has a ".git" FILE that
// points at the real directory. Checking only for a directory would classify every
// worktree as "no repository" and anchor its refs to a single subdirectory.
func findRepositoryRoot(filePath string) string {
	currentDirectory := filepath.Dir(filePath)
	for {
		if _, statError := os.Lstat(filepath.Join(currentDirectory, ".git")); statError == nil {
			return currentDirectory
		}
		parentDirectory := filepath.Dir(currentDirectory)
		if parentDirectory == currentDirectory {
			return ""
		}
		currentDirectory = parentDirectory
	}
}

// hashFileSHA256 returns the lowercase hex sha256 of a regular file of at most
// maxFileRefHashBytes.
func hashFileSHA256(filePath string) (string, error) {
	return hashFileSHA256WithLimit(filePath, maxFileRefHashBytes)
}

// hashFileSHA256WithLimit is hashFileSHA256 with an explicit size cap, so tests can
// exercise the over-the-cap path without writing 32 MiB.
//
// Junior Tip [stat BEFORE open, then verify the handle]: on the read side this path comes
// from STORED data, i.e. anything a writer put in the tenant. Opening a FIFO blocks
// forever, and reading /dev/zero never ends. os.Stat refuses non-regular files before any
// open; the second check on the opened handle closes the window where the path is swapped
// between the two calls; LimitReader stops a file that grows while we read it.
func hashFileSHA256WithLimit(filePath string, maxBytes int64) (string, error) {
	pathInfo, statError := os.Stat(filePath)
	if statError != nil {
		return "", statError
	}
	if !pathInfo.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filePath)
	}
	if pathInfo.Size() > maxBytes {
		return "", fmt.Errorf("%s is %d bytes, over the %d byte hashing cap", filePath, pathInfo.Size(), maxBytes)
	}
	openedFile, openError := os.Open(filePath)
	if openError != nil {
		return "", openError
	}
	defer openedFile.Close()
	return hashOpenedRegularFile(openedFile, maxBytes)
}

// hashOpenedRegularFile hashes an ALREADY OPENED handle after proving it is a regular
// file within the cap. Shared by the write side (hashFileSHA256WithLimit) and the read
// side (hashInspectedFile), so "what may be hashed" has one definition.
func hashOpenedRegularFile(openedFile *os.File, maxBytes int64) (string, error) {
	handleInfo, handleStatError := openedFile.Stat()
	if handleStatError != nil {
		return "", handleStatError
	}
	if !handleInfo.Mode().IsRegular() || handleInfo.Size() > maxBytes {
		return "", fmt.Errorf("%s changed type or size while being opened", openedFile.Name())
	}
	hasher := sha256.New()
	copiedBytes, copyError := io.Copy(hasher, io.LimitReader(openedFile, maxBytes+1))
	if copyError != nil {
		return "", copyError
	}
	if copiedBytes > maxBytes {
		return "", fmt.Errorf("%s grew past the %d byte hashing cap while being read", openedFile.Name(), maxBytes)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// fingerprintEditedFiles hashes each edited file NOW and returns the refs, plus how many
// paths could not be fingerprinted (missing, not regular, too big, unreadable, or past
// maxFileRefsPerDelta).
func fingerprintEditedFiles(filePaths []string) (refs []fileRef, skippedCount int) {
	for _, filePath := range filePaths {
		if len(refs) >= maxFileRefsPerDelta {
			skippedCount++
			continue
		}
		contentHash, hashError := hashFileSHA256(filePath)
		if hashError != nil {
			skippedCount++
			continue
		}
		rootDirectory := findRepositoryRoot(filePath)
		if rootDirectory == "" {
			rootDirectory = filepath.Dir(filePath)
		}
		relativePath, relativeError := filepath.Rel(rootDirectory, filePath)
		if relativeError != nil {
			skippedCount++
			continue
		}
		refs = append(refs, fileRef{
			Root:   rootDirectory,
			Path:   filepath.ToSlash(relativePath),
			SHA256: contentHash,
		})
	}
	return refs, skippedCount
}

// attachFileRefsToRecords attaches the same refs to every episodic record of one delta
// (coarse on purpose: we do not know which chunk edited which file, and the flag rate is
// measured before refining).
//
// Junior Tip [stop at the first failure]: a failed PATCH has already burned its retries
// (~1.5 s of backoff). If the server is refusing PATCH, the next record would burn the
// same time inside a Stop hook with a 30 s timeout; the refs are a nice-to-have, the
// hook's time is not. One log line says how many records were left without refs.
func attachFileRefsToRecords(ctx context.Context, cfg config, mem *client.Memory, sessionID string, recordIDs []int64, refs []fileRef) {
	if len(refs) == 0 {
		return
	}
	for recordIndex, recordID := range recordIDs {
		if !attachFileRefs(ctx, cfg, mem, sessionID, recordID, refs) {
			if remainingCount := len(recordIDs) - recordIndex - 1; remainingCount > 0 {
				logLine(cfg, fmt.Sprintf("file-refs: skipping %d more record(s) of this delta after the failure above (session=%s)",
					remainingCount, sessionID))
			}
			return
		}
	}
}

// attachFileRefs merge-patches metadata.file_refs onto the episodic record a chunk created
// and reports whether it was attached. It logs exactly one line and never returns an error:
// the chunk is already delivered, so a failure here costs only the validity check for this
// record, never the memory itself.
//
// Junior Tip [merge patch, so only OUR key travels]: the server applies the metadata as an
// RFC 7396 merge patch (ADR-0035): keys not sent are untouched and arrays are replaced
// whole. Sending only file_refs cannot clobber what the extraction agents write into the
// same column — no read-modify-write, no lost update.
func attachFileRefs(ctx context.Context, cfg config, mem *client.Memory, sessionID string, recordID int64, refs []fileRef) bool {
	if len(refs) == 0 || recordID == 0 {
		return true // nothing to attach is not a failure
	}
	patchOutcome := deliverWithRetry(ctx, func() error {
		return mem.Update(ctx, recordID, map[string]interface{}{
			"metadata": map[string]interface{}{fileRefsMetadataKey: refs},
		})
	})
	if patchOutcome.err != nil {
		logLine(cfg, fmt.Sprintf("file-refs: NOT attached to record #%d after %d attempt(s): %v (session=%s)",
			recordID, patchOutcome.attemptsMade, patchOutcome.err, sessionID))
		return false
	}
	logLine(cfg, fmt.Sprintf("file-refs: attached %d ref(s) to record #%d (session=%s)", len(refs), recordID, sessionID))
	return true
}
