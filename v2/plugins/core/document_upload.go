package core

// document_upload.go — turns the documents a session edited into server-side attachments.
// One domain: "at persist time, upload each edited DOCUMENT as an attachment of the first
// episodic record this delta created, and remember the root record id on its file_ref".
// The rules that decide WHICH files qualify are in document_upload_rules.go; the ref
// fingerprint itself in file_refs.go; the single PATCH that carries refs and ids to the
// episodic is attachFileRefsToRecords.
//
// Why: the file_refs hash says "this file changed since the memory was written"; the
// attachment keeps WHAT the file said then. The ⚠ line flags the older versions.

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

// maxDocumentUploadsPerDelta bounds the uploads of one persist. A turn that edits more than
// five documents is a bulk rewrite; the next turn is another persist, and nothing here may
// stretch a hook that holds the end of the user's turn.
const maxDocumentUploadsPerDelta = 5

// documentUploadPhaseBudget is the wall-clock cap on the WHOLE upload phase.
//
// Junior Tip [why the phase has its own budget]: the Stop hook has a fixed timeout and the
// attach PATCH (the only thing that makes file_refs useful) runs AFTER the uploads. Without
// a budget, five slow uploads with retries could eat the hook's time and the PATCH would
// never run — the attachments would exist on the server with no ref pointing at them. 10 s
// leaves the rest of the hook for the PATCH. The budget is inherited by deliverWithRetry
// through the context, so a retry backoff past the deadline returns instead of sleeping.
const documentUploadPhaseBudget = 10 * time.Second

// uploadEditedDocuments uploads every qualifying document of the delta as an attachment of
// deliveredRecordIDs[0] and returns the SAME refs with UploadRecordID filled for each file
// that was uploaded. It never returns an error and never changes delivery confirmation: a
// skipped or failed upload simply leaves UploadRecordID == 0.
//
// Junior Tip [one anchor, the first record]: a long delta is split into several episodic
// chunks and we do not know which chunk talked about which file (the same coarseness as
// attachFileRefsToRecords). The first record is a stable, deterministic home for the
// attachments; the refs PATCH sent to every record carries the ids, so the pointer is
// reachable from whichever record recall returns.
//
// Junior Tip [stop at the first failed upload]: a failed upload has already burned its
// retries (~1.5 s of backoff). A server that is refusing uploads would burn the same time
// on the next file inside a Stop hook; the attachments are a nice-to-have, the hook's time
// is not. Same reasoning as attachFileRefsToRecords.
func uploadEditedDocuments(ctx context.Context, cfg config, mem *client.Memory, sessionID string,
	workingDirectory string, deliveredRecordIDs []int64, refs []fileRef) []fileRef {
	return uploadEditedDocumentsWithBudget(ctx, cfg, mem, sessionID, workingDirectory, deliveredRecordIDs, refs,
		documentUploadPhaseBudget)
}

// uploadEditedDocumentsWithBudget is uploadEditedDocuments with an explicit phase budget,
// so a test can prove the budget cuts a slow server without waiting the real 10 s (same
// pattern as hashFileSHA256WithLimit).
func uploadEditedDocumentsWithBudget(ctx context.Context, cfg config, mem *client.Memory, sessionID string,
	workingDirectory string, deliveredRecordIDs []int64, refs []fileRef, phaseBudget time.Duration) []fileRef {
	if len(deliveredRecordIDs) == 0 || len(refs) == 0 {
		return refs
	}
	anchorRecordID := deliveredRecordIDs[0]
	uploadContext, cancelUploadPhase := context.WithTimeout(ctx, phaseBudget)
	defer cancelUploadPhase()

	// Junior Tip [built lazily]: newFileRefCheckRun resolves symlinks on disk. A delta that
	// edited only code (the common case) never passes the text rules, so it never pays for it.
	var checkRun *fileRefCheckRun
	skipCounts := map[documentSkipReason]int{}
	claimedUploadSlots := 0

	for refIndex := range refs {
		ref := refs[refIndex]
		if reason := documentSkipReasonBeforeDisk(ref); reason != "" {
			skipCounts[reason]++
			continue
		}
		if checkRun == nil {
			checkRun = newFileRefCheckRun(workingDirectory)
		}
		absolutePath, locationReason := documentSkipReasonForLocation(checkRun, ref)
		if locationReason != "" {
			skipCounts[locationReason]++
			continue
		}
		// Junior Tip [the cap is checked BEFORE the read, and claims its slot there]: the
		// cap bounds disk reads and network calls alike. A candidate that gets a slot but
		// then fails to read still spends it; otherwise five unreadable files followed by
		// more would let a single delta read an unbounded number of files.
		if claimedUploadSlots >= maxDocumentUploadsPerDelta {
			skipCounts[skipOverDeltaCap]++
			continue
		}
		claimedUploadSlots++
		contentBytes, readReason := readDocumentForUpload(absolutePath, ref.SHA256, maxDocumentUploadBytes)
		if readReason != "" {
			skipCounts[readReason]++
			continue
		}

		baseName := filepath.Base(ref.Path)
		var uploadResult *client.UploadResult
		uploadOutcome := deliverWithRetry(uploadContext, func() error {
			attemptResult, uploadError := mem.UploadFile(uploadContext, baseName, contentBytes, sessionID, anchorRecordID)
			if uploadError != nil {
				return uploadError
			}
			uploadResult = attemptResult
			return nil
		})
		failureText := ""
		if uploadOutcome.err != nil {
			failureText = uploadOutcome.err.Error()
		} else if uploadResult == nil || uploadResult.RecordID <= 0 {
			// Accepted without a root id: nothing to point at, and retrying would duplicate.
			failureText = "the server accepted the upload but returned no record id"
		}
		if failureText != "" {
			logLine(cfg, fmt.Sprintf("file-upload: NOT uploaded %s after %d attempt(s): %s (session=%s)",
				baseName, uploadOutcome.attemptsMade, failureText, sessionID))
			break
		}
		refs[refIndex].UploadRecordID = uploadResult.RecordID
		logLine(cfg, fmt.Sprintf("file-upload: uploaded %s (%d bytes) as record #%d attached to #%d (session=%s)",
			baseName, len(contentBytes), uploadResult.RecordID, anchorRecordID, sessionID))
	}
	logDocumentSkipSummary(cfg, sessionID, skipCounts)
	return refs
}

// logDocumentSkipSummary writes the single summary line, unless the only skips are
// not_document: a delta that edited only code would otherwise log on every turn.
func logDocumentSkipSummary(cfg config, sessionID string, skipCounts map[documentSkipReason]int) {
	summary, totalSkipped := formatDocumentSkipSummary(skipCounts)
	if totalSkipped == skipCounts[skipNotDocument] {
		return
	}
	logLine(cfg, fmt.Sprintf("file-upload: skipped %d (%s) (session=%s)", totalSkipped, summary, sessionID))
}
