package core

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// document_upload_budget_test.go — the two ways an upload must NOT be trusted or waited
// for: a server slower than the phase budget, and an acceptance that names no record.
// Both were mutations that survived the first test round (2026-12-03), so each has a test.

// twoDocumentRepository builds a repository with two documents and returns their refs.
func twoDocumentRepository(testContext *testing.T) (repository string, refs []fileRef) {
	testContext.Helper()
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository = filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	for _, documentName := range []string{"first.md", "second.md"} {
		content := "content of " + documentName
		writeTestFile(testContext, filepath.Join(repository, documentName), content)
		refs = append(refs, fileRef{Root: repository, Path: documentName, SHA256: hexSHA256Of(content)})
	}
	return repository, refs
}

// The phase budget is what leaves time for the refs PATCH inside the Stop hook. A server
// that takes 3 s per upload must be abandoned at the budget, not waited for.
func TestTheUploadPhaseBudgetAbandonsASlowServer(testContext *testing.T) {
	repository, refs := twoDocumentRepository(testContext)
	fake := &uploadFakeServer{uploadDelay: 3 * time.Second}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	startedAt := time.Now()
	returnedRefs := uploadEditedDocumentsWithBudget(context.Background(), cfg, memory, "sess-slow", repository,
		[]int64{1}, refs, 300*time.Millisecond)
	elapsed := time.Since(startedAt)

	if elapsed > 2*time.Second {
		testContext.Errorf("the phase took %s with a 300 ms budget: the budget does not bound it", elapsed)
	}
	for _, returnedRef := range returnedRefs {
		if returnedRef.UploadRecordID != 0 {
			testContext.Errorf("an abandoned upload left an id on the ref: %+v", returnedRef)
		}
	}
	if pluginLog := readPluginLog(testContext, cfg); !strings.Contains(pluginLog, "file-upload: NOT uploaded first.md") {
		testContext.Errorf("the abandoned upload must be logged:\n%s", pluginLog)
	}
}

// An acceptance without a record id gives the ref nothing to point at. Storing 0 as if it
// were an id, or trying the next document against a server answering like that, is wrong.
func TestAnAcceptedUploadWithoutARecordIDIsNotTrusted(testContext *testing.T) {
	repository, refs := twoDocumentRepository(testContext)
	fake := &uploadFakeServer{omitRecordID: true}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "sess-noid", repository, []int64{1}, refs)

	if uploads := fake.recordedUploads(); len(uploads) != 1 {
		testContext.Errorf("uploads = %d, want exactly 1: the phase must stop after an acceptance without an id", len(uploads))
	}
	for _, returnedRef := range returnedRefs {
		if returnedRef.UploadRecordID != 0 {
			testContext.Errorf("a ref got an id the server never sent: %+v", returnedRef)
		}
	}
	pluginLog := readPluginLog(testContext, cfg)
	if !strings.Contains(pluginLog, "returned no record id") {
		testContext.Errorf("the missing id must be logged:\n%s", pluginLog)
	}
	if strings.Contains(pluginLog, "file-upload: uploaded") {
		testContext.Errorf("the log claims an upload that has no record:\n%s", pluginLog)
	}
}

// A base name reaches the log line, so a name carrying a newline could forge a log entry.
// The location rule refuses such a path before any upload or log line is produced.
func TestAPathWithControlCharactersNeverReachesTheUploadOrTheLog(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository := filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	forgedName := "notes\nfile-upload: uploaded forged.md"
	writeTestFile(testContext, filepath.Join(repository, forgedName+".md"), "forged")
	refs := []fileRef{{Root: repository, Path: forgedName + ".md", SHA256: hexSHA256Of("forged")}}
	fake := &uploadFakeServer{}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "sess-forge", repository, []int64{1}, refs)

	if len(fake.recordedUploads()) != 0 || returnedRefs[0].UploadRecordID != 0 {
		testContext.Errorf("a path with a newline was uploaded: %+v", returnedRefs[0])
	}
	if pluginLog := readPluginLog(testContext, cfg); strings.Contains(pluginLog, "uploaded forged.md") {
		testContext.Errorf("the forged text reached the log:\n%s", pluginLog)
	}
}
