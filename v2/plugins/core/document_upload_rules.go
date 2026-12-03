package core

// document_upload_rules.go — the SELECTION rules of the document attachments. One domain:
// "given a file_ref the session just fingerprinted, may its bytes leave this machine as an
// attachment, and if not, which rule said no". The orchestration (budget, cap, the upload
// call, the logs) lives in document_upload.go.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// maxDocumentUploadBytes is the largest document uploaded as an attachment.
//
// Junior Tip [calibration, measured 2026-12-03]: 332 .md files in the Anhur workspace on
// 2026-12-03: p50 8 KiB, p95 43 KiB, p99 71 KiB, max 92 KiB. 128 KiB sits above the max of
// that sample, so honest notes and specs always fit, while a pasted log or a generated dump
// named *.txt (megabytes) does not. The cap also bounds what one Stop hook may read into
// memory and push over the network: 5 uploads x 128 KiB = 640 KiB worst case.
const maxDocumentUploadBytes = 128 << 10

// documentSkipReason names the first rule that refused a ref. The string is what the
// summary log line prints, so the values are part of the log contract.
type documentSkipReason string

// The skip reasons, in the exact order the rules are evaluated.
const (
	skipNotDocument             documentSkipReason = "not_document"
	skipHiddenPath              documentSkipReason = "hidden_path"
	skipSecretName              documentSkipReason = "secret_name"
	skipUntrustedRoot           documentSkipReason = "untrusted_root"
	skipOutsideRoot             documentSkipReason = "outside_root"
	skipOverDeltaCap            documentSkipReason = "over_delta_cap"
	skipUnreadableOrTooBig      documentSkipReason = "unreadable_or_too_big"
	skipChangedSinceFingerprint documentSkipReason = "changed_since_fingerprint"
)

// documentSkipReasonsInOrder is the evaluation order, also used to print the summary.
var documentSkipReasonsInOrder = []documentSkipReason{
	skipNotDocument, skipHiddenPath, skipSecretName, skipUntrustedRoot,
	skipOutsideRoot, skipOverDeltaCap, skipUnreadableOrTooBig, skipChangedSinceFingerprint,
}

// documentExtensions is the allowlist: prose a person wrote, not code. Code already lives
// in the repository and the file_refs hash is enough to flag it; a document is the thing
// whose CONTENT is worth searching later.
var documentExtensions = map[string]struct{}{
	".md": {}, ".markdown": {}, ".txt": {}, ".rst": {}, ".adoc": {}, ".pdf": {}, ".docx": {},
}

// secretNameFragments are lowercase substrings that make a base name look like it holds a
// secret. Deliberately broad: "tokenizer.md" is refused too, and that is the cheap side to
// err on — a missed upload costs a search hit, a leaked credential costs far more.
var secretNameFragments = []string{
	"secret", "credential", "password", "passwd", "token",
	"apikey", "api_key", "api-key", "private", "id_rsa",
}

// documentSkipReasonBeforeDisk applies the three rules that need only the path TEXT:
// not_document, hidden_path, secret_name. It returns "" when none of them refuses.
//
// Junior Tip [why these three run first, and never touch the disk]: a stat on a path is
// itself an access. Most refs of a normal delta are code, and a hidden or secret-looking
// path is exactly the kind we must not even stat or open. Keeping the cheap, text-only
// rules in their own function makes "returns before the disk" true by construction, and
// the tests prove it with paths that do not exist.
func documentSkipReasonBeforeDisk(ref fileRef) documentSkipReason {
	if _, isDocument := documentExtensions[strings.ToLower(filepath.Ext(ref.Path))]; !isDocument {
		return skipNotDocument
	}
	for _, pathComponent := range strings.Split(ref.Path, "/") {
		if strings.HasPrefix(pathComponent, ".") {
			return skipHiddenPath
		}
	}
	lowerBaseName := strings.ToLower(filepath.Base(ref.Path))
	for _, secretFragment := range secretNameFragments {
		if strings.Contains(lowerBaseName, secretFragment) {
			return skipSecretName
		}
	}
	return ""
}

// documentSkipReasonForLocation applies untrusted_root and outside_root and, when both
// pass, returns the absolute path to read. A non-empty reason means "refused".
//
// Junior Tip [same trust rule as the read side]: trustsRoot decides which directories this
// hook may look at when memories come BACK; reusing it for what goes OUT means the plugin
// has one definition of "the session's project", not two that drift. An empty or unusable
// working directory trusts nothing, so nothing is uploaded — silent, never wrong.
// validatedRefPath is the same containment check the read side runs; a ref it rejects
// cannot be proven inside its root, so it is reported as outside_root.
func documentSkipReasonForLocation(checkRun *fileRefCheckRun, ref fileRef) (absolutePath string, reason documentSkipReason) {
	if !checkRun.trustsRoot(filepath.Clean(ref.Root)) {
		return "", skipUntrustedRoot
	}
	joinedPath, isUsable := validatedRefPath(ref)
	if !isUsable || !resolvesInsideRoot(ref.Root, joinedPath) {
		return "", skipOutsideRoot
	}
	return joinedPath, ""
}

// readDocumentForUpload reads the bytes to upload and proves they are the bytes whose
// hash is stored. It returns unreadable_or_too_big or changed_since_fingerprint on refusal.
//
// Junior Tip [the bytes uploaded must be the bytes hashed]: the fingerprint was taken
// before the network round trips of the delivery, and the user may have kept editing since.
// Uploading "whatever is on disk now" next to a stored hash of an older version would make
// the later "this file changed" flag lie: the attachment would already contain the change.
// So the bytes read here are hashed again and compared with ref.SHA256; on a mismatch the
// document is skipped and the ref stays honest. Hashing the bytes we hold (not re-reading
// the file) also means there is no window between "checked" and "sent".
//
// Junior Tip [stat BEFORE open, then verify the handle]: same defensive shape as
// hashFileSHA256WithLimit — a FIFO blocks open forever, /dev/zero never ends, a file can
// be swapped or grow between calls. Stat refuses non-regular files before any open, the
// second check on the handle closes the swap window, and LimitReader(max+1) stops a file
// that grows while it is read (one extra byte is how "grew" is detected).
func readDocumentForUpload(absolutePath string, expectedSHA256 string, maxBytes int64) ([]byte, documentSkipReason) {
	pathInfo, statError := os.Stat(absolutePath)
	if statError != nil || !pathInfo.Mode().IsRegular() || pathInfo.Size() > maxBytes {
		return nil, skipUnreadableOrTooBig
	}
	openedFile, openError := os.Open(absolutePath)
	if openError != nil {
		return nil, skipUnreadableOrTooBig
	}
	defer openedFile.Close()
	handleInfo, handleStatError := openedFile.Stat()
	if handleStatError != nil || !handleInfo.Mode().IsRegular() || handleInfo.Size() > maxBytes {
		return nil, skipUnreadableOrTooBig
	}
	contentBytes, readError := io.ReadAll(io.LimitReader(openedFile, maxBytes+1))
	if readError != nil || int64(len(contentBytes)) > maxBytes {
		return nil, skipUnreadableOrTooBig
	}
	contentDigest := sha256.Sum256(contentBytes)
	if !strings.EqualFold(hex.EncodeToString(contentDigest[:]), expectedSHA256) {
		return nil, skipChangedSinceFingerprint
	}
	return contentBytes, ""
}

// formatDocumentSkipSummary renders the per-reason counters in evaluation order and
// returns the total, e.g. "not_document=1 hidden_path=0 ...".
func formatDocumentSkipSummary(skipCounts map[documentSkipReason]int) (summary string, totalSkipped int) {
	summaryParts := make([]string, 0, len(documentSkipReasonsInOrder))
	for _, reason := range documentSkipReasonsInOrder {
		summaryParts = append(summaryParts, fmt.Sprintf("%s=%d", reason, skipCounts[reason]))
		totalSkipped += skipCounts[reason]
	}
	return strings.Join(summaryParts, " "), totalSkipped
}
