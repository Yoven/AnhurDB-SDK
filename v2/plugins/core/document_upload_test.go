package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// document_upload_test.go — the selection rules, the read helper and the per-delta cap.

// itoa keeps the expected log lines readable.
func itoa(value int) string { return strconv.Itoa(value) }

func TestDocumentSkipReasonBeforeDisk(testContext *testing.T) {
	testCases := []struct {
		name       string
		path       string
		wantReason documentSkipReason
	}{
		{name: "markdown is accepted", path: "docs/notes.md", wantReason: ""},
		{name: "upper-case extension is accepted", path: "docs/NOTES.MD", wantReason: ""},
		{name: "every allowlisted extension", path: "a/b.docx", wantReason: ""},
		{name: "code is not a document", path: "main.go", wantReason: skipNotDocument},
		{name: "no extension is not a document", path: "docs/README", wantReason: skipNotDocument},
		{name: "not_document wins over hidden_path", path: ".github/workflow.yml", wantReason: skipNotDocument},
		{name: "hidden directory", path: ".claude/notes.md", wantReason: skipHiddenPath},
		{name: "hidden nested directory", path: "docs/.drafts/notes.md", wantReason: skipHiddenPath},
		{name: "hidden file", path: "docs/.notes.md", wantReason: skipHiddenPath},
		{name: "password in the name", path: "docs/Passwords.md", wantReason: skipSecretName},
		{name: "api-key in the name", path: "docs/my-api-key.txt", wantReason: skipSecretName},
		{name: "api_key in the name", path: "docs/API_KEY.txt", wantReason: skipSecretName},
		{name: "token in the name", path: "docs/token-notes.md", wantReason: skipSecretName},
		{name: "a secret-looking DIRECTORY is not a secret name", path: "private/notes.md", wantReason: ""},
		{name: "hidden_path wins over secret_name", path: ".secrets/credentials.md", wantReason: skipHiddenPath},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			if gotReason := documentSkipReasonBeforeDisk(fileRef{Root: "/does/not/exist", Path: testCase.path}); gotReason != testCase.wantReason {
				subTest.Errorf("documentSkipReasonBeforeDisk(%q) = %q, want %q", testCase.path, gotReason, testCase.wantReason)
			}
		})
	}
}

func TestDocumentSkipReasonForLocation(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository := filepath.Join(workspace, "repo")
	foreignRepository := filepath.Join(workspace, "foreign")
	outsideDirectory := filepath.Join(workspace, "outside")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(repository, "docs", "notes.md"), "notes")
	writeTestFile(testContext, filepath.Join(foreignRepository, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(outsideDirectory, "stolen.md"), "stolen")
	if linkError := os.Symlink(outsideDirectory, filepath.Join(repository, "docs", "link")); linkError != nil {
		testContext.Skipf("symlinks unavailable: %v", linkError)
	}
	checkRun := newFileRefCheckRun(repository)

	testCases := []struct {
		name       string
		ref        fileRef
		wantReason documentSkipReason
	}{
		{name: "inside the session's project", ref: fileRef{Root: repository, Path: "docs/notes.md", SHA256: hexSHA256Of("notes")}, wantReason: ""},
		{name: "a repository that is not the session's", ref: fileRef{Root: foreignRepository, Path: "x.md", SHA256: hexSHA256Of("x")}, wantReason: skipUntrustedRoot},
		{name: "the filesystem root", ref: fileRef{Root: "/", Path: "etc/motd.txt", SHA256: hexSHA256Of("x")}, wantReason: skipUntrustedRoot},
		{name: "a symlink that leaves the root", ref: fileRef{Root: repository, Path: "docs/link/stolen.md", SHA256: hexSHA256Of("stolen")}, wantReason: skipOutsideRoot},
		{name: "a path that climbs out of the root", ref: fileRef{Root: repository, Path: "../outside/stolen.md", SHA256: hexSHA256Of("stolen")}, wantReason: skipOutsideRoot},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			absolutePath, gotReason := documentSkipReasonForLocation(checkRun, testCase.ref)
			if gotReason != testCase.wantReason {
				subTest.Errorf("reason = %q, want %q", gotReason, testCase.wantReason)
			}
			if (gotReason == "") != (absolutePath != "") {
				subTest.Errorf("absolutePath = %q with reason %q: a path is returned exactly when nothing refused", absolutePath, gotReason)
			}
		})
	}
	unknownRun := newFileRefCheckRun("")
	if _, gotReason := documentSkipReasonForLocation(unknownRun, fileRef{Root: repository, Path: "docs/notes.md", SHA256: hexSHA256Of("notes")}); gotReason != skipUntrustedRoot {
		testContext.Errorf("an unknown working directory gave %q, want untrusted_root", gotReason)
	}
}

func TestReadDocumentForUpload(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	const content = "exactly these bytes"
	documentPath := filepath.Join(workspace, "doc.md")
	writeTestFile(testContext, documentPath, content)
	directoryPath := filepath.Join(workspace, "directory.md")
	if mkdirError := os.MkdirAll(directoryPath, 0o755); mkdirError != nil {
		testContext.Fatal(mkdirError)
	}

	testCases := []struct {
		name         string
		path         string
		expectedHash string
		maxBytes     int64
		wantReason   documentSkipReason
		wantContent  string
	}{
		{name: "exact match", path: documentPath, expectedHash: hexSHA256Of(content), maxBytes: 1024, wantContent: content},
		{name: "hash compared case-insensitively", path: documentPath, expectedHash: strings.ToUpper(hexSHA256Of(content)), maxBytes: 1024, wantContent: content},
		{name: "exactly at the cap is accepted", path: documentPath, expectedHash: hexSHA256Of(content), maxBytes: int64(len(content)), wantContent: content},
		{name: "one byte over the cap", path: documentPath, expectedHash: hexSHA256Of(content), maxBytes: int64(len(content)) - 1, wantReason: skipUnreadableOrTooBig},
		{name: "not a regular file", path: directoryPath, expectedHash: hexSHA256Of(content), maxBytes: 1024, wantReason: skipUnreadableOrTooBig},
		{name: "missing file", path: filepath.Join(workspace, "gone.md"), expectedHash: hexSHA256Of(content), maxBytes: 1024, wantReason: skipUnreadableOrTooBig},
		{name: "hash of another version", path: documentPath, expectedHash: hexSHA256Of("an older version"), maxBytes: 1024, wantReason: skipChangedSinceFingerprint},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			contentBytes, gotReason := readDocumentForUpload(testCase.path, testCase.expectedHash, testCase.maxBytes)
			if gotReason != testCase.wantReason {
				subTest.Fatalf("reason = %q, want %q", gotReason, testCase.wantReason)
			}
			if string(contentBytes) != testCase.wantContent {
				subTest.Errorf("content = %q, want %q", contentBytes, testCase.wantContent)
			}
		})
	}
}

func TestTheDocumentSizeCapIsTheMeasuredOne(testContext *testing.T) {
	if maxDocumentUploadBytes != 128<<10 || maxDocumentUploadsPerDelta != 5 {
		testContext.Errorf("caps = %d bytes / %d uploads, want 131072 / 5", maxDocumentUploadBytes, maxDocumentUploadsPerDelta)
	}
}

// The three rules that need no disk must answer BEFORE any stat or open: a ref whose root
// and file do not exist is still reported as not_document / hidden_path / secret_name,
// never as untrusted_root or unreadable_or_too_big, and the server is never contacted.
func TestTextOnlyRulesReturnBeforeTouchingTheDisk(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	missingRoot := filepath.Join(workspace, "no-such-repository")
	refs := []fileRef{
		{Root: missingRoot, Path: "main.go", SHA256: hexSHA256Of("x")},
		{Root: missingRoot, Path: "docs/.hidden/notes.md", SHA256: hexSHA256Of("x")},
		{Root: missingRoot, Path: "docs/password-list.md", SHA256: hexSHA256Of("x")},
	}
	fake := &uploadFakeServer{}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "sess-text", workspace, []int64{4242}, refs)

	if len(fake.recordedEvents()) != 0 {
		testContext.Errorf("the server was contacted: %v", fake.recordedEvents())
	}
	for _, returnedRef := range returnedRefs {
		if returnedRef.UploadRecordID != 0 {
			testContext.Errorf("ref %+v was uploaded", returnedRef)
		}
	}
	wantSummary := "file-upload: skipped 3 (not_document=1 hidden_path=1 secret_name=1 untrusted_root=0 outside_root=0 " +
		"over_delta_cap=0 unreadable_or_too_big=0 changed_since_fingerprint=0) (session=sess-text)"
	if pluginLog := readPluginLog(testContext, cfg); !strings.Contains(pluginLog, wantSummary) {
		testContext.Errorf("log lacks the summary line %q:\n%s", wantSummary, pluginLog)
	}
}

func TestPerDeltaCapAndSummaryLine(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository := filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	var refs []fileRef
	const documentCount = maxDocumentUploadsPerDelta + 2
	for documentNumber := 0; documentNumber < documentCount; documentNumber++ {
		content := fmt.Sprintf("document number %d", documentNumber)
		relativePath := fmt.Sprintf("docs/doc%d.md", documentNumber)
		writeTestFile(testContext, filepath.Join(repository, relativePath), content)
		refs = append(refs, fileRef{Root: repository, Path: relativePath, SHA256: hexSHA256Of(content)})
	}
	fake := &uploadFakeServer{nextRecordID: 100}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "sess-cap", repository, []int64{7, 8}, refs)

	if uploads := fake.recordedUploads(); len(uploads) != maxDocumentUploadsPerDelta {
		testContext.Fatalf("uploads = %d, want the cap of %d", len(uploads), maxDocumentUploadsPerDelta)
	}
	for _, upload := range fake.recordedUploads() {
		if upload.fields["linked_episodic_id"] != "7" {
			testContext.Errorf("anchored at %s, want the FIRST delivered id (7)", upload.fields["linked_episodic_id"])
		}
	}
	for refIndex, returnedRef := range returnedRefs {
		wantUploaded := refIndex < maxDocumentUploadsPerDelta
		if (returnedRef.UploadRecordID != 0) != wantUploaded {
			testContext.Errorf("ref #%d UploadRecordID = %d, want uploaded=%v", refIndex, returnedRef.UploadRecordID, wantUploaded)
		}
	}
	if pluginLog := readPluginLog(testContext, cfg); !strings.Contains(pluginLog, "file-upload: skipped 2 (") || !strings.Contains(pluginLog, "over_delta_cap=2") {
		testContext.Errorf("summary must report over_delta_cap=2:\n%s", pluginLog)
	}
}

func TestADocumentEditedAfterTheFingerprintIsNotUploaded(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository := filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(repository, "notes.md"), "version two, edited after the fingerprint")
	refs := []fileRef{{Root: repository, Path: "notes.md", SHA256: hexSHA256Of("version one")}}
	fake := &uploadFakeServer{}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "sess-race", repository, []int64{1}, refs)

	if len(fake.recordedEvents()) != 0 || returnedRefs[0].UploadRecordID != 0 {
		testContext.Errorf("a changed document was uploaded: events=%v ref=%+v", fake.recordedEvents(), returnedRefs[0])
	}
	if pluginLog := readPluginLog(testContext, cfg); !strings.Contains(pluginLog, "changed_since_fingerprint=1") {
		testContext.Errorf("summary must report changed_since_fingerprint=1:\n%s", pluginLog)
	}
}

func TestNothingToUploadReturnsTheRefsUnchanged(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	refs := []fileRef{{Root: workspace, Path: "notes.md", SHA256: hexSHA256Of("x")}}
	fake := &uploadFakeServer{}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)

	if returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "s", workspace, nil, refs); len(returnedRefs) != 1 || returnedRefs[0] != refs[0] {
		testContext.Errorf("no delivered ids: refs changed to %+v", returnedRefs)
	}
	if returnedRefs := uploadEditedDocuments(context.Background(), cfg, memory, "s", workspace, []int64{1}, nil); len(returnedRefs) != 0 {
		testContext.Errorf("no refs: returned %+v", returnedRefs)
	}
	if len(fake.recordedEvents()) != 0 {
		testContext.Errorf("requests were sent: %v", fake.recordedEvents())
	}
}

func TestACancelledContextUploadsNothingAndDoesNotPanic(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository := filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(repository, "notes.md"), "notes")
	refs := []fileRef{{Root: repository, Path: "notes.md", SHA256: hexSHA256Of("notes")}}
	fake := &uploadFakeServer{}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)
	cancelledContext, cancelContext := context.WithCancel(context.Background())
	cancelContext()

	returnedRefs := uploadEditedDocuments(cancelledContext, cfg, memory, "sess-cancel", repository, []int64{1}, refs)

	if returnedRefs[0].UploadRecordID != 0 {
		testContext.Errorf("a cancelled context produced an upload id: %+v", returnedRefs[0])
	}
	if pluginLog := readPluginLog(testContext, cfg); !strings.Contains(pluginLog, "file-upload: NOT uploaded notes.md") {
		testContext.Errorf("the failure must be logged:\n%s", pluginLog)
	}
}

func TestFileRefsWithAndWithoutUploadRecordIDStillParse(testContext *testing.T) {
	rawMetadata := `{"file_refs":[` +
		`{"root":"/r","path":"a.md","sha256":"` + hexSHA256Of("a") + `","upload_record_id":55},` +
		`{"root":"/r","path":"b.md","sha256":"` + hexSHA256Of("b") + `"}]}`
	refs := parseFileRefs(rawMetadata)
	if len(refs) != 2 || refs[0].UploadRecordID != 55 || refs[1].UploadRecordID != 0 {
		testContext.Errorf("refs = %+v", refs)
	}
}
