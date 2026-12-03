package core

// persist.go — o caminho de ESCRITA: do hook Stop/SessionEnd até o AnhurDB (ou a
// fila). Um domínio: "persistir o delta desta conversa sem nunca perder um turno".
// A leitura/render do recall mora em core.go+format_memory.go; a fila com estado
// em queue_store.go/queue_bridge.go. Regra do corte (~300, CLAUDE.md).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

// hookInput is the JSON Claude Code pipes to a hook on stdin. Stop hooks include transcript_path;
// SessionEnd may not, so we fall back to the documented transcript location using session_id+cwd.
type hookInput struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
}

// cmdPersist ingests the transcript lines added since the last run (cursor-based), so each Stop
// persists only the new turn. On a write failure the chunk is queued to disk for retry.
func cmdPersist(ctx context.Context, cfg config, mem *client.Memory) {
	var input hookInput
	_ = json.NewDecoder(os.Stdin).Decode(&input)
	persistHookInput(ctx, cfg, mem, input)
}

// persistHookInput is the body of cmdPersist once stdin is decoded. PreCompact
// (precompact.go) reuses it with the payload IT already read — stdin can only be
// consumed once, so the decode and the work had to come apart.
func persistHookInput(ctx context.Context, cfg config, mem *client.Memory, input hookInput) {

	// Junior Tip [drain the backlog on EVERY persist, 2026-07-08]: flushQueue used to
	// run ONLY on cmdRecall (SessionStart). In a long-running session that queued a
	// chunk during a transient DB-down (e.g. a stack restart), the backlog then sat
	// on disk until the NEXT session start — could be hours. Persist runs every few
	// minutes, so flushing here first drains queued chunks opportunistically the
	// moment the DB is reachable again. Order matters: drain the OLD backlog before
	// adding this turn's chunk, so recovered memories keep their original ordering.
	backlog := flushQueue(ctx, cfg, mem)

	// Junior Tip [reconciliar DEPOIS de drenar, 2026-07-31]: a reconciliação só age
	// com a fila vazia (ver reconcileSession), e drenar primeiro é o que dá a ela a
	// chance de estar vazia. Invertida a ordem, um chunk que a fila entregaria neste
	// mesmo persist ainda estaria lá e a reconciliação se recusaria a rodar por
	// causa dele. Roda a cada persist, não só no SessionEnd: um SessionEnd pode
	// nunca acontecer — máquina desligada, processo morto — e é justamente esse o
	// cenário que produz o buraco.
	if recovered := reconcileSession(ctx, cfg, mem, input.SessionID, backlog); recovered > 0 {
		logLine(cfg, fmt.Sprintf("persist: reconciliation recovered %d archived line(s) that never reached AnhurDB", recovered))
	}

	path := resolveTranscript(input)
	if path == "" {
		logLine(cfg, "persist: transcript not found (session="+input.SessionID+")")
		return
	}
	sessionID := input.SessionID
	if sessionID == "" {
		sessionID = "anon-" + filepath.Base(path)
	}

	// Archive the FULL verbatim transcript (thinking + tools included) on EVERY persist,
	// independent of the filtered episodic delta below. A session with no new dialogue lines
	// still refreshes the archive. Best-effort and isolated — see archiveTranscript.
	archiveTranscript(cfg, sessionID, path)

	lines, oversizedLines, err := readLines(path)
	if err != nil {
		logLine(cfg, "persist: cannot read transcript (session="+sessionID+"): "+err.Error())
		return
	}
	cursorFile := filepath.Join(cfg.cursorDir(), sanitize(sessionID))
	last := readCursor(cursorFile)
	// Junior Tip [falhar ALTO, sem travar, 2026-12-02]: uma linha acima de
	// maxTranscriptLineBytes (saída de ferramenta gigante) não é persistida — mas o
	// resto da sessão é. Loga só as linhas NOVAS deste persist, para o aviso aparecer
	// uma vez e não a cada Stop, e sempre com a sessão e o tamanho, para dar para
	// achar a linha no transcript.
	for _, skippedLine := range oversizedLines {
		if skippedLine.lineNumber > last {
			logLine(cfg, fmt.Sprintf("persist: WARNING transcript line %d is %d bytes (> %d) — skipped, NOT persisted (session=%s)",
				skippedLine.lineNumber, skippedLine.byteCount, maxTranscriptLineBytes, sessionID))
		}
	}
	if len(lines) <= last {
		return // nothing new since the last persist
	}

	text := extractConversation(cfg, lines[last:])
	// Advance the cursor unconditionally: these lines are now processed (every chunk
	// below is either sent or queued — never dropped).
	writeCursor(cursorFile, len(lines))
	if strings.TrimSpace(text) == "" {
		return // the new lines were only tool noise we don't persist (or empty)
	}

	// Junior Tip [no-silent-loss chunking, 2026-06-20]: a long delta is split into
	// maxChunkChars-sized pieces and EACH is persisted (queued on failure), instead of
	// truncating to the last maxChunkChars and dropping the rest. Every chunk stays a
	// search-/extraction-friendly size and nothing is lost.
	// Junior Tip [hash o arquivo ANTES de falar com a rede, 2026-12-02]: o hash
	// descreve o estado do arquivo logo depois deste turno. Cada chamada de rede
	// abaixo (CreateSession, ingest, retentativas) leva de centenas de ms a segundos,
	// e o usuário pode editar o mesmo arquivo nesse intervalo — o hash tardio
	// registraria um estado que a memória NÃO descreve. Ver file_refs.go.
	fileRefs, skippedRefCount := fingerprintEditedFiles(collectEditedFilePaths(lines[last:]))
	if skippedRefCount > 0 {
		logLine(cfg, fmt.Sprintf("file-refs: %d edited file(s) not fingerprinted (missing, not regular, too big or over the cap) (session=%s)",
			skippedRefCount, sessionID))
	}
	allDelivered, deliveredRecordIDs := deliverSessionText(ctx, cfg, mem, sessionID, text)
	if allDelivered {
		// Todos os chunks aceitos: o AnhurDB confirmou até aqui. Ver reconcile.go
		// para por que este cursor é separado do de tentativa.
		markDeliveryConfirmed(cfg, sessionID, len(lines))
	}
	logLine(cfg, fmt.Sprintf("persist: lines %d-%d (session=%s)", last+1, len(lines), sessionID))
	// DEPOIS da confirmação e do log, de propósito — ver deliverSessionText. Os uploads
	// de documentos vêm ANTES do PATCH para que UMA só chamada leve refs e ids.
	fileRefs = uploadEditedDocuments(ctx, cfg, mem, sessionID, sessionWorkingDirectory(input.Cwd), deliveredRecordIDs, fileRefs)
	attachFileRefsToRecords(ctx, cfg, mem, sessionID, deliveredRecordIDs, fileRefs)
}

// ── lossless transcript archive ──────────────────────────────────────────────

// archiveTranscript copies the complete session transcript — Claude Code's verbatim ground
// truth, including thinking blocks and full untruncated tool I/O that the episodic feed
// deliberately drops — to a durable archive directory. It is the LOSSLESS counterpart to
// the filtered cortex feed: the extraction pipeline keeps seeing clean dialogue, while the
// archive guarantees nothing from the session is ever lost.
//
// Junior Tip [whole-file overwrite, keyed by session, 2026-07-14]: the transcript is copied
// in FULL each persist to <archiveDir>/<sessionID>.jsonl, overwriting the prior copy. So the
// archive always holds the latest complete transcript with ZERO delta/cursor bookkeeping —
// no chance of a gap, duplicate, or reordering (the same failure modes the episodic path
// works hard to avoid). At session end the file is final.
//
// Junior Tip [best-effort + isolated, 2026-07-14]: archiving must never affect the durable
// cortex feed. Every failure path only logs and returns; it never touches the episodic
// persist, the queue, or the exit code. Mode 0600 (dir 0700) because the transcript holds
// verbatim secrets — same restriction the rest of the plugin uses.
func archiveTranscript(cfg config, sessionID, transcriptPath string) {
	if !cfg.archive {
		return
	}
	if err := os.MkdirAll(cfg.archiveDir, 0o700); err != nil {
		logLine(cfg, "archive: cannot create archive dir: "+err.Error())
		recordArchiveFailure(cfg, "cannot create archive dir: "+err.Error())
		return
	}
	source, openErr := os.Open(transcriptPath)
	if openErr != nil {
		logLine(cfg, "archive: cannot read transcript: "+openErr.Error())
		recordArchiveFailure(cfg, "cannot read transcript: "+openErr.Error())
		return
	}
	defer source.Close()

	// Atomic publish: stream into a sibling temp file, then rename (atomic on one
	// filesystem). Streaming via io.Copy keeps a large transcript off the heap.
	dest := filepath.Join(cfg.archiveDir, sanitize(sessionID)+".jsonl")
	tmp := dest + ".tmp"
	tmpFile, createErr := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if createErr != nil {
		logLine(cfg, "archive: cannot create temp file: "+createErr.Error())
		recordArchiveFailure(cfg, "cannot create temp file: "+createErr.Error())
		return
	}
	if _, copyErr := io.Copy(tmpFile, source); copyErr != nil {
		tmpFile.Close()
		_ = os.Remove(tmp)
		logLine(cfg, "archive: copy failed: "+copyErr.Error())
		recordArchiveFailure(cfg, "copy failed: "+copyErr.Error())
		return
	}
	if closeErr := tmpFile.Close(); closeErr != nil {
		_ = os.Remove(tmp)
		logLine(cfg, "archive: temp close failed: "+closeErr.Error())
		recordArchiveFailure(cfg, "temp close failed: "+closeErr.Error())
		return
	}
	if renameErr := os.Rename(tmp, dest); renameErr != nil {
		_ = os.Remove(tmp)
		logLine(cfg, "archive: rename failed: "+renameErr.Error())
		recordArchiveFailure(cfg, "rename failed: "+renameErr.Error())
		return
	}
	// Chegou aqui: existe uma cópia local completa e fresca desta sessão. Limpar o
	// marcador é obrigatório — ver a Junior Tip de clearArchiveFailure.
	clearArchiveFailure(cfg)
}

// resolveTranscript returns the transcript path, preferring the one the hook provided and falling
// back to the documented location built from cwd + session_id.
func resolveTranscript(input hookInput) string {
	if input.TranscriptPath != "" && fileExists(input.TranscriptPath) {
		return input.TranscriptPath
	}
	if input.SessionID != "" && input.Cwd != "" {
		munged := strings.ReplaceAll(input.Cwd, "/", "-")
		guess := filepath.Join(homeDir(), ".claude", "projects", munged, input.SessionID+".jsonl")
		if fileExists(guess) {
			return guess
		}
	}
	return ""
}
