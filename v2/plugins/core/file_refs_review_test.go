package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// file_refs_review_test.go — as três proteções acrescentadas na revisão de 2026-12-02:
// o teto de bytes hasheados por execução do hook, a contenção DEPOIS de seguir symlinks,
// e parar de anexar file_refs no primeiro PATCH que falha.

func TestEvaluateFileRefsStopsHashingWhenTheRunBudgetIsSpent(testContext *testing.T) {
	repository := filepath.Join(resolvedTempDir(testContext), "repo")
	writeTestFile(testContext, filepath.Join(repository, "first.go"), "0123456789")
	writeTestFile(testContext, filepath.Join(repository, "second.go"), "0123456789")
	refs := []fileRef{
		{Root: repository, Path: "first.go", SHA256: hexSHA256Of("old first")},
		{Root: repository, Path: "second.go", SHA256: hexSHA256Of("old second")},
	}
	checkRun := newFileRefCheckRun(filepath.Dir(repository))
	checkRun.remainingBytes = 15 // room for the first 10-byte file, not for the second

	stale, unverifiableCount := evaluateFileRefs(refs, checkRun)

	if len(stale) != 1 || stale[0].displayPath != "first.go" {
		testContext.Errorf("stale = %+v, want only first.go (the one the budget paid for)", stale)
	}
	if unverifiableCount != 1 {
		testContext.Errorf("unverifiable = %d, want 1: a file the budget cannot pay for is NOT stale", unverifiableCount)
	}
	if _, hashed := checkRun.hashByPath[filepath.Join(repository, "second.go")]; hashed {
		testContext.Error("second.go was hashed past the budget")
	}
	if checkRun.remainingBytes != 5 {
		testContext.Errorf("remaining budget = %d, want 5 (15 - 10)", checkRun.remainingBytes)
	}
}

func TestEvaluateFileRefsRefusesASymlinkThatLeavesTheRoot(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	repository := filepath.Join(workspace, "repo")
	outsideDirectory := filepath.Join(workspace, "outside")
	writeTestFile(testContext, filepath.Join(repository, "kept.go"), "kept")
	writeTestFile(testContext, filepath.Join(outsideDirectory, "secret.txt"), "secret")
	if linkError := os.Symlink(outsideDirectory, filepath.Join(repository, "link")); linkError != nil {
		testContext.Skipf("symlinks unavailable: %v", linkError)
	}
	checkRun := newFileRefCheckRun(workspace)

	// The stored hash does NOT match: without the resolved containment test this would
	// come back as "changed", i.e. one leaked bit about a file outside the repository.
	stale, unverifiableCount := evaluateFileRefs(
		[]fileRef{{Root: repository, Path: "link/secret.txt", SHA256: hexSHA256Of("guess")}}, checkRun)

	if len(stale) != 0 || unverifiableCount != 1 {
		testContext.Errorf("stale=%+v unverifiable=%d, want none stale and 1 unverifiable", stale, unverifiableCount)
	}
	if len(checkRun.hashByPath) != 0 {
		testContext.Errorf("a file outside the root was hashed: %v", checkRun.hashByPath)
	}
}

// An honest ref whose Root is REACHED through a symlink must still be checked: resolving
// only the file and not the root would reject every ref on such a machine.
func TestEvaluateFileRefsAcceptsARootReachedThroughASymlink(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	realRepository := filepath.Join(workspace, "real-repo")
	writeTestFile(testContext, filepath.Join(realRepository, "kept.go"), "new content")
	linkedRepository := filepath.Join(workspace, "linked-repo")
	if linkError := os.Symlink(realRepository, linkedRepository); linkError != nil {
		testContext.Skipf("symlinks unavailable: %v", linkError)
	}

	stale, unverifiableCount := evaluateFileRefs(
		[]fileRef{{Root: linkedRepository, Path: "kept.go", SHA256: hexSHA256Of("old content")}}, newFileRefCheckRun(workspace))

	if len(stale) != 1 || stale[0].reason != staleReasonChanged || unverifiableCount != 0 {
		testContext.Errorf("stale=%+v unverifiable=%d, want kept.go changed", stale, unverifiableCount)
	}
}

func TestAttachFileRefsToRecordsStopsAtTheFirstFailure(testContext *testing.T) {
	shortenRetryBackoffForTest(testContext)
	fake := &refsFakeServer{patchStatus: http.StatusInternalServerError}
	server := httptest.NewServer(fake.handler())
	testContext.Cleanup(server.Close)
	cfg := newReconcileConfig(testContext)
	refs := []fileRef{{Root: "/repo", Path: "a.go", SHA256: hexSHA256Of("a")}}

	attachFileRefsToRecords(context.Background(), cfg, newReconcileMemory(testContext, server.URL),
		"sess-refs", []int64{11, 12, 13}, refs)

	patches := fake.recordedPatches()
	if len(patches) != maxDeliveryAttempts {
		testContext.Fatalf("PATCH attempts = %d, want %d: only the FIRST record may spend its retries", len(patches), maxDeliveryAttempts)
	}
	for _, patch := range patches {
		if patch.path != "/api/v1/records/11" {
			testContext.Errorf("PATCH went to %s after record 11 failed", patch.path)
		}
	}
	if pluginLog := readPluginLog(testContext, cfg); !strings.Contains(pluginLog, "file-refs: skipping 2 more record(s)") {
		testContext.Errorf("log lacks the skip line:\n%s", pluginLog)
	}
}

func TestAttachFileRefsToRecordsPatchesEveryRecordOfTheDelta(testContext *testing.T) {
	fake := &refsFakeServer{}
	server := httptest.NewServer(fake.handler())
	testContext.Cleanup(server.Close)
	cfg := newReconcileConfig(testContext)
	refs := []fileRef{{Root: "/repo", Path: "a.go", SHA256: hexSHA256Of("a")}}

	attachFileRefsToRecords(context.Background(), cfg, newReconcileMemory(testContext, server.URL),
		"sess-refs", []int64{11, 12, 13}, refs)

	patches := fake.recordedPatches()
	if len(patches) != 3 {
		testContext.Fatalf("PATCH count = %d, want 3 (one per delivered chunk)", len(patches))
	}
	for patchIndex, wantPath := range []string{"/api/v1/records/11", "/api/v1/records/12", "/api/v1/records/13"} {
		if patches[patchIndex].path != wantPath {
			testContext.Errorf("PATCH %d went to %s, want %s", patchIndex, patches[patchIndex].path, wantPath)
		}
	}
}

// The refs are attached only AFTER the delivery is recorded as confirmed. If the PATCH ran
// first and the hook died inside it, the next persist would see "delivered but not
// confirmed" and reconciliation would send the same delta again — a duplicated memory.
func TestFileRefsAreAttachedOnlyAfterTheDeliveryIsConfirmed(testContext *testing.T) {
	transcriptPath, _, _ := editedRepository(testContext, "Edit")
	cfg := newReconcileConfig(testContext)
	confirmedAtPatchTime := -1
	fake := &refsFakeServer{}
	fake.onPatch = func() {
		confirmedAtPatchTime = readCursor(confirmedCursorPath(cfg, "sess-refs"))
	}
	server := httptest.NewServer(fake.handler())
	testContext.Cleanup(server.Close)

	persistHookInput(context.Background(), cfg, newReconcileMemory(testContext, server.URL),
		hookInput{SessionID: "sess-refs", TranscriptPath: transcriptPath})

	if len(fake.recordedPatches()) != 1 {
		testContext.Fatalf("PATCH count = %d, want 1", len(fake.recordedPatches()))
	}
	if confirmedAtPatchTime != 3 {
		testContext.Errorf("confirmed cursor when the PATCH arrived = %d, want 3 (all 3 transcript lines already confirmed)", confirmedAtPatchTime)
	}
}
