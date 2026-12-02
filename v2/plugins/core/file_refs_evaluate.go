package core

// file_refs_evaluate.go — a COMPARAÇÃO dos file_refs guardados com o disco de agora.
// Um domínio: "dado o que o AnhurDB devolveu, quais destes arquivos mudaram — sem
// jamais confiar no dado guardado". A escrita mora em file_refs.go; o encaixe no
// recall por turno em turn_recall_file_refs.go.

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxFileRefDisplayRunes bounds a stored relative path. It is rendered into the model's
// context, so an absurdly long one is rejected rather than truncated.
const maxFileRefDisplayRunes = 200

// The two reasons a memory is flagged.
const (
	staleReasonChanged = "changed"
	staleReasonRemoved = "removed"
)

// staleFile is one file that was edited when a memory was written and differs now.
type staleFile struct {
	displayPath string // the ref's relative Path, already validated
	reason      string // staleReasonChanged or staleReasonRemoved
}

// maxFileRefHashBytesPerRun bounds the bytes ONE hook run may hash across all refs.
//
// Junior Tip [the per-file cap is not enough]: up to 4 candidates x 50 refs x 32 MiB is
// 6.4 GiB of hashing if the stored refs point at large files — tens of seconds in front
// of a prompt, ended only by the 10 s hook timeout. Legitimate refs are source files
// (kilobytes), so 64 MiB per run is never reached by honest data. Measured on this
// workstation on 2026-12-02: hashing 64 MiB through hashFileSHA256 took 21-24 ms (n=5,
// warm page cache, SHA extensions). A cold disk is I/O-bound instead, which is exactly
// why the bound is on BYTES and not on a hash count.
const maxFileRefHashBytesPerRun = 64 << 20

// fileRefCheckRun is the state one hook run shares across every ref it evaluates: the
// directories this session works in (the only places a stored Root may point at), the
// hashes already computed (one file named by many refs is read once) and how many bytes
// may still be hashed.
type fileRefCheckRun struct {
	workingDirectories []string          // cleaned; the hook's cwd as given and with symlinks resolved
	homeDirectory      string            // cleaned; "" when unknown
	hashByPath         map[string]string // absolute path -> lowercase hex sha256
	remainingBytes     int64
}

// newFileRefCheckRun starts a run anchored at the session's working directory. An empty
// or relative workingDirectory yields a run that trusts no root: every ref is
// unverifiable, which is the safe answer when we do not know where the session works.
func newFileRefCheckRun(workingDirectory string) *fileRefCheckRun {
	checkRun := &fileRefCheckRun{hashByPath: map[string]string{}, remainingBytes: maxFileRefHashBytesPerRun}
	if userHome, homeError := os.UserHomeDir(); homeError == nil && filepath.IsAbs(userHome) {
		checkRun.homeDirectory = filepath.Clean(userHome)
	}
	if !filepath.IsAbs(workingDirectory) {
		return checkRun
	}
	cleanWorkingDirectory := filepath.Clean(workingDirectory)
	checkRun.workingDirectories = append(checkRun.workingDirectories, cleanWorkingDirectory)
	// The cwd comes from Claude Code, not from stored data, so resolving it is safe.
	if resolvedDirectory, resolveError := filepath.EvalSymlinks(cleanWorkingDirectory); resolveError == nil &&
		resolvedDirectory != cleanWorkingDirectory {
		checkRun.workingDirectories = append(checkRun.workingDirectories, resolvedDirectory)
	}
	return checkRun
}

// trustsRoot decides, WITHOUT touching the stored path, whether a ref's Root is a place
// this session may look at. cleanRoot must be cleaned and absolute.
//
// Junior Tip [the stored Root is attacker-controlled — security review 2026-12-02]: Root
// comes from the tenant. If any absolute Root were accepted, a stored ref
// {root:"/etc", path:"shadow"} would make this hook stat and hash files anywhere, and
// the resulting "removed"/"differs" note is an oracle for their existence and content;
// a Root under /net or another automount point would even make the stat reach out over
// the network. So a Root is used only when it is tied to the directory the session is
// ALREADY working in: (a) the working directory itself or something below it, or (b) a
// repository (it holds .git) that contains the working directory. Case (b) stats only
// an ANCESTOR of the trusted cwd, never an arbitrary stored path. "/" and the home
// directory are never roots: they contain everything, so "contains the cwd" proves
// nothing about them.
//
// The price: a memory about ANOTHER project, recalled from here, is unverifiable instead
// of checked. That is the right side to err on — unverifiable is silent, not wrong.
func (checkRun *fileRefCheckRun) trustsRoot(cleanRoot string) bool {
	if filepath.Dir(cleanRoot) == cleanRoot || (checkRun.homeDirectory != "" && cleanRoot == checkRun.homeDirectory) {
		return false
	}
	for _, workingDirectory := range checkRun.workingDirectories {
		if cleanRoot == workingDirectory || isStrictlyInside(workingDirectory, cleanRoot) {
			return true
		}
		if isStrictlyInside(cleanRoot, workingDirectory) {
			if _, gitStatError := os.Lstat(filepath.Join(cleanRoot, ".git")); gitStatError == nil {
				return true
			}
		}
	}
	return false
}

// isStrictlyInside reports whether candidatePath is a descendant of directory (not the
// directory itself). Both must already be cleaned, absolute paths.
func isStrictlyInside(directory string, candidatePath string) bool {
	relativePath, relativeError := filepath.Rel(directory, candidatePath)
	return relativeError == nil && relativePath != "." && relativePath != ".." &&
		!strings.HasPrefix(relativePath, ".."+string(filepath.Separator))
}

// resolvesInsideRoot repeats the containment test AFTER following symlinks.
//
// Junior Tip [lexical containment is not enough]: "link/secret" is lexically inside Root,
// but if "link" is a symlink to /home/user/.ssh the hook would hash a file outside the
// repository, and changed/unchanged would leak one bit about it per recall. Resolving
// BOTH sides matters: Root itself often sits under a symlinked path (/home -> /data/home),
// and comparing a resolved file with an unresolved root would reject every honest ref.
func resolvesInsideRoot(rootDirectory string, absolutePath string) bool {
	resolvedRoot, rootError := filepath.EvalSymlinks(rootDirectory)
	resolvedPath, pathError := filepath.EvalSymlinks(absolutePath)
	if rootError != nil || pathError != nil {
		return false
	}
	return isStrictlyInside(resolvedRoot, resolvedPath)
}

// validatedRefPath checks a stored ref and returns the absolute path to read.
// isUsable=false means the ref is unusable and the disk must not be touched for it.
//
// Junior Tip [stored data is untrusted — path traversal]: file_refs comes from the tenant,
// i.e. from anyone who ever wrote into it. If Path were joined without checks, "../../.ssh/x"
// or an absolute Path would make the hook open and HASH files outside the repository, and
// the changed/unchanged answer would leak whether such a file exists and what it holds. The
// containment test uses filepath.Rel on the CLEANED join: a result that starts with ".."
// (or is ".") escaped Root or names Root itself.
func validatedRefPath(ref fileRef) (absolutePath string, isUsable bool) {
	if !filepath.IsAbs(ref.Root) || strings.ContainsRune(ref.Root, 0) {
		return "", false
	}
	if ref.Path == "" || utf8.RuneCountInString(ref.Path) > maxFileRefDisplayRunes {
		return "", false
	}
	for _, pathRune := range ref.Path {
		// Cc controls and Cf format characters (bidi overrides): the path is shown to the
		// model, and a newline or an invisible override could forge a fake line.
		if unicode.IsControl(pathRune) || unicode.Is(unicode.Cf, pathRune) {
			return "", false
		}
	}
	nativePath := filepath.FromSlash(ref.Path)
	if filepath.IsAbs(nativePath) || strings.HasPrefix(ref.Path, "/") {
		return "", false
	}
	cleanRoot := filepath.Clean(ref.Root)
	joinedPath := filepath.Clean(filepath.Join(cleanRoot, nativePath))
	if !isStrictlyInside(cleanRoot, joinedPath) {
		return "", false
	}
	decodedHash, decodeError := hex.DecodeString(ref.SHA256)
	if decodeError != nil || len(decodedHash) != 32 {
		return "", false
	}
	return joinedPath, true
}

// evaluateFileRefs compares each ref with the disk and returns the files that are stale
// plus how many refs could not be verified. checkRun carries the session's working
// directories, the hashes already computed in this hook run and the bytes that may still
// be hashed (newFileRefCheckRun).
//
// Junior Tip [unverifiable is NOT stale]: a ref whose Root is not a directory on this
// machine was written elsewhere (another computer, a repo not checked out here). Calling
// that "changed" would flag every memory a laptop wrote when read from a desktop, and a
// warning that fires everywhere teaches the model to ignore it. Only "I looked at this
// machine's file and it differs, or is gone" earns a flag.
func evaluateFileRefs(refs []fileRef, checkRun *fileRefCheckRun) (stale []staleFile, unverifiableCount int) {
	for _, ref := range refs {
		absolutePath, valid := validatedRefPath(ref)
		if !valid {
			unverifiableCount++
			continue
		}
		// BEFORE any stat on a stored path — see trustsRoot.
		if !checkRun.trustsRoot(filepath.Clean(ref.Root)) {
			unverifiableCount++
			continue
		}
		rootInfo, rootError := os.Stat(ref.Root)
		if rootError != nil || !rootInfo.IsDir() {
			unverifiableCount++
			continue
		}
		fileInfo, statError := os.Stat(absolutePath)
		if statError != nil {
			if errors.Is(statError, fs.ErrNotExist) {
				stale = append(stale, staleFile{displayPath: ref.Path, reason: staleReasonRemoved})
			} else {
				unverifiableCount++
			}
			continue
		}
		if !fileInfo.Mode().IsRegular() || fileInfo.Size() > maxFileRefHashBytes {
			unverifiableCount++
			continue
		}
		currentHash, cached := checkRun.hashByPath[absolutePath]
		if !cached {
			if fileInfo.Size() > checkRun.remainingBytes || !resolvesInsideRoot(ref.Root, absolutePath) {
				unverifiableCount++
				continue
			}
			var hashError error
			currentHash, hashError = hashFileSHA256(absolutePath)
			if hashError != nil {
				unverifiableCount++
				continue
			}
			checkRun.remainingBytes -= fileInfo.Size()
			checkRun.hashByPath[absolutePath] = currentHash
		}
		if currentHash != strings.ToLower(ref.SHA256) {
			stale = append(stale, staleFile{displayPath: ref.Path, reason: staleReasonChanged})
		}
	}
	return stale, unverifiableCount
}
