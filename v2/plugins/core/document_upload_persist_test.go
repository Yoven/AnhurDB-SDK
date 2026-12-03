package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

// document_upload_persist_test.go — the attachments end to end: the Stop hook against a
// fake server that, besides sessions/ingest/PATCH (refsFakeServer), serves the multipart
// POST /api/v1/upload and records the ORDER of every request it receives.

// recordedUpload is one POST /api/v1/upload the fake received.
type recordedUpload struct {
	filename string
	content  string
	fields   map[string]string
}

// uploadFakeServer wraps refsFakeServer and adds the upload route.
type uploadFakeServer struct {
	refsFakeServer
	uploadMutex  sync.Mutex
	uploadStatus int // 0 = accept with 202
	// uploadDelay makes the upload route wait before answering (a slow server).
	uploadDelay time.Duration
	// omitRecordID makes an accepted upload answer WITHOUT a record_id.
	omitRecordID bool
	nextRecordID int64 // id handed to the next accepted upload; incremented per upload
	uploads      []recordedUpload
	events       []string // "METHOD path" of every request, in arrival order
}

// handler serves the upload route itself and delegates everything else to refsFakeServer,
// recording the arrival order of both.
func (fake *uploadFakeServer) handler() http.Handler {
	inner := fake.refsFakeServer.handler()
	return http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		fake.uploadMutex.Lock()
		fake.events = append(fake.events, httpRequest.Method+" "+httpRequest.URL.Path)
		fake.uploadMutex.Unlock()
		if httpRequest.URL.Path != "/api/v1/upload" {
			inner.ServeHTTP(responseWriter, httpRequest)
			return
		}
		if parseError := httpRequest.ParseMultipartForm(1 << 20); parseError != nil {
			http.Error(responseWriter, `{"error":"bad multipart"}`, http.StatusBadRequest)
			return
		}
		uploadedFile, uploadedHeader, formError := httpRequest.FormFile("file")
		if formError != nil {
			http.Error(responseWriter, `{"error":"missing file"}`, http.StatusBadRequest)
			return
		}
		defer uploadedFile.Close()
		uploadedBytes, _ := io.ReadAll(uploadedFile)
		fake.uploadMutex.Lock()
		fake.uploads = append(fake.uploads, recordedUpload{
			filename: uploadedHeader.Filename,
			content:  string(uploadedBytes),
			fields: map[string]string{
				"mode":               httpRequest.FormValue("mode"),
				"session_id":         httpRequest.FormValue("session_id"),
				"linked_episodic_id": httpRequest.FormValue("linked_episodic_id"),
			},
		})
		status := fake.uploadStatus
		fake.nextRecordID++
		assignedRecordID := fake.nextRecordID
		answerDelay := fake.uploadDelay
		withoutRecordID := fake.omitRecordID
		fake.uploadMutex.Unlock()
		if answerDelay > 0 {
			// Wait, but give up when the client hangs up, so closing the test server never blocks.
			select {
			case <-time.After(answerDelay):
			case <-httpRequest.Context().Done():
				return
			}
		}
		if status != 0 {
			http.Error(responseWriter, `{"error":"upload refused"}`, status)
			return
		}
		responseWriter.Header().Set("Content-Type", "application/json")
		responseWriter.WriteHeader(http.StatusAccepted)
		acceptedBody := map[string]interface{}{"message": "accepted", "status": "processing"}
		if !withoutRecordID {
			acceptedBody["record_id"] = assignedRecordID
		}
		_ = json.NewEncoder(responseWriter).Encode(acceptedBody)
	})
}

func (fake *uploadFakeServer) recordedUploads() []recordedUpload {
	fake.uploadMutex.Lock()
	defer fake.uploadMutex.Unlock()
	return append([]recordedUpload{}, fake.uploads...)
}

func (fake *uploadFakeServer) recordedEvents() []string {
	fake.uploadMutex.Lock()
	defer fake.uploadMutex.Unlock()
	return append([]string{}, fake.events...)
}

// isolateHomeForTest points $HOME at a directory inside the test workspace so the trust
// rule's "never the home directory or an ancestor" check never depends on where the
// machine's temp directory happens to live (see file_refs_trust_test.go).
func isolateHomeForTest(testContext *testing.T, workspace string) {
	testContext.Helper()
	fakeHome := filepath.Join(workspace, "fake-home")
	if mkdirError := os.MkdirAll(fakeHome, 0o755); mkdirError != nil {
		testContext.Fatal(mkdirError)
	}
	testContext.Setenv("HOME", fakeHome)
}

// startUploadFake starts the fake and returns a Memory pointed at it.
func startUploadFake(testContext *testing.T, fake *uploadFakeServer) *client.Memory {
	testContext.Helper()
	server := httptest.NewServer(fake.handler())
	testContext.Cleanup(server.Close)
	return newReconcileMemory(testContext, server.URL)
}

// documentTranscript lays a transcript whose last turn edited every given absolute path.
func documentTranscript(testContext *testing.T, workspace string, editedPaths ...string) string {
	testContext.Helper()
	userLine, _ := json.Marshal(map[string]interface{}{"type": "user", "message": map[string]interface{}{"content": "please update the notes"}})
	assistantText, _ := json.Marshal(map[string]interface{}{"type": "assistant",
		"message": map[string]interface{}{"content": []map[string]interface{}{{"type": "text", "text": "updating them now"}}}})
	transcriptLines := []string{string(userLine), string(assistantText)}
	for _, editedPath := range editedPaths {
		transcriptLines = append(transcriptLines, assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": editedPath}))
	}
	transcriptPath := filepath.Join(workspace, "transcript.jsonl")
	if writeError := os.WriteFile(transcriptPath, []byte(strings.Join(transcriptLines, "\n")+"\n"), 0o600); writeError != nil {
		testContext.Fatal(writeError)
	}
	return transcriptPath
}

// documentRepository builds workspace/repo (with .git) holding docs/notes.md and main.go.
func documentRepository(testContext *testing.T) (workspace string, repository string, notesContent string, notesPath string, codePath string) {
	testContext.Helper()
	workspace = resolvedTempDir(testContext)
	isolateHomeForTest(testContext, workspace)
	repository = filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	notesContent = "# Notes\n\nthe design decision is X\n"
	notesPath = filepath.Join(repository, "docs", "notes.md")
	codePath = filepath.Join(repository, "main.go")
	writeTestFile(testContext, notesPath, notesContent)
	writeTestFile(testContext, codePath, "package main")
	return workspace, repository, notesContent, notesPath, codePath
}

// runPersistWithCwd runs persistHookInput against the fake with the given hook cwd.
func runPersistWithCwd(testContext *testing.T, fake *uploadFakeServer, transcriptPath string, hookCwd string) (config, string) {
	testContext.Helper()
	shortenRetryBackoffForTest(testContext)
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)
	persistHookInput(context.Background(), cfg, memory,
		hookInput{SessionID: "sess-docs", TranscriptPath: transcriptPath, Cwd: hookCwd})
	return cfg, readPluginLog(testContext, cfg)
}

// attachedRefsOf decodes the file_refs of the last PATCH as generic maps, so a test can
// assert that a key is ABSENT (not merely zero).
func attachedRefsOf(testContext *testing.T, fake *uploadFakeServer) []map[string]interface{} {
	testContext.Helper()
	patches := fake.recordedPatches()
	if len(patches) == 0 {
		testContext.Fatal("no PATCH was sent: the refs were not attached")
	}
	var decodedMetadata struct {
		FileRefs []map[string]interface{} `json:"file_refs"`
	}
	if decodeError := json.Unmarshal([]byte(patches[len(patches)-1].metadata), &decodedMetadata); decodeError != nil {
		testContext.Fatalf("metadata is not a JSON string holding an object: %v", decodeError)
	}
	return decodedMetadata.FileRefs
}

func TestPersistUploadsTheEditedDocumentOnlyAndCarriesItsIdInTheSinglePatch(testContext *testing.T) {
	workspace, repository, notesContent, notesPath, codePath := documentRepository(testContext)
	transcriptPath := documentTranscript(testContext, workspace, notesPath, codePath)
	fake := &uploadFakeServer{nextRecordID: 9000}
	_, pluginLog := runPersistWithCwd(testContext, fake, transcriptPath, repository)

	uploads := fake.recordedUploads()
	if len(uploads) != 1 {
		testContext.Fatalf("uploads = %d, want exactly 1 (the .md; the .go is code)\n%s", len(uploads), pluginLog)
	}
	uploaded := uploads[0]
	if uploaded.filename != "notes.md" || uploaded.content != notesContent {
		testContext.Errorf("uploaded %q with %q, want notes.md with the exact file bytes", uploaded.filename, uploaded.content)
	}
	wantFields := map[string]string{"mode": "chat", "session_id": "sess-docs", "linked_episodic_id": "4242"}
	for fieldName, wantValue := range wantFields {
		if uploaded.fields[fieldName] != wantValue {
			testContext.Errorf("form field %s = %q, want %q", fieldName, uploaded.fields[fieldName], wantValue)
		}
	}
	if patches := fake.recordedPatches(); len(patches) != 1 {
		testContext.Fatalf("PATCH requests = %d, want 1: one PATCH carries refs and ids", len(patches))
	}
	for _, attachedRef := range attachedRefsOf(testContext, fake) {
		switch attachedRef["path"] {
		case "docs/notes.md":
			if attachedRef["upload_record_id"] != float64(9001) {
				testContext.Errorf("notes.md upload_record_id = %v, want the server's 9001", attachedRef["upload_record_id"])
			}
		case "main.go":
			if _, present := attachedRef["upload_record_id"]; present {
				testContext.Errorf("main.go carries upload_record_id %v: code is never uploaded", attachedRef["upload_record_id"])
			}
		default:
			testContext.Errorf("unexpected ref %v", attachedRef)
		}
	}
	if !strings.Contains(pluginLog, "file-upload: uploaded notes.md ("+itoa(len(notesContent))+" bytes) as record #9001 attached to #4242 (session=sess-docs)") {
		testContext.Errorf("log lacks the uploaded line:\n%s", pluginLog)
	}
	if strings.Contains(pluginLog, "file-upload: skipped") {
		testContext.Errorf("a code-only skip must not produce a summary line:\n%s", pluginLog)
	}
}

func TestPersistUploadFailureStillAttachesRefsAndConfirmsDelivery(testContext *testing.T) {
	workspace, repository, _, notesPath, _ := documentRepository(testContext)
	secondNotes := filepath.Join(repository, "docs", "second.md")
	writeTestFile(testContext, secondNotes, "second")
	transcriptPath := documentTranscript(testContext, workspace, notesPath, secondNotes)
	fake := &uploadFakeServer{uploadStatus: http.StatusInternalServerError}
	cfg, pluginLog := runPersistWithCwd(testContext, fake, transcriptPath, repository)

	if uploads := fake.recordedUploads(); len(uploads) != maxDeliveryAttempts {
		testContext.Errorf("upload requests = %d, want %d: three attempts for the first document, then STOP (not %d)",
			len(uploads), maxDeliveryAttempts, 2*maxDeliveryAttempts)
	}
	refs := attachedRefsOf(testContext, fake)
	if len(refs) != 2 {
		testContext.Fatalf("refs attached = %d, want 2", len(refs))
	}
	for _, attachedRef := range refs {
		if _, present := attachedRef["upload_record_id"]; present {
			testContext.Errorf("ref %v has upload_record_id although every upload failed", attachedRef)
		}
	}
	if !strings.Contains(pluginLog, "file-upload: NOT uploaded notes.md after 3 attempt(s)") {
		testContext.Errorf("log lacks the NOT uploaded line:\n%s", pluginLog)
	}
	if confirmed := readCursor(confirmedCursorPath(cfg, "sess-docs")); confirmed != 4 {
		testContext.Errorf("confirmed cursor = %d, want 4: an upload failure never undoes delivery confirmation", confirmed)
	}
	store, storeError := queueStoreFor(cfg)
	if storeError != nil {
		testContext.Fatal(storeError)
	}
	if pendingItems, _ := store.ListPending(); len(pendingItems) != 0 {
		testContext.Errorf("an upload failure queued %d chunk(s)", len(pendingItems))
	}
}

func TestPersistFromAnotherWorkingDirectoryUploadsNothing(testContext *testing.T) {
	workspace, _, _, notesPath, _ := documentRepository(testContext)
	unrelatedDirectory := filepath.Join(workspace, "unrelated")
	if mkdirError := os.MkdirAll(unrelatedDirectory, 0o755); mkdirError != nil {
		testContext.Fatal(mkdirError)
	}
	transcriptPath := documentTranscript(testContext, workspace, notesPath)
	fake := &uploadFakeServer{}
	_, pluginLog := runPersistWithCwd(testContext, fake, transcriptPath, unrelatedDirectory)

	if uploads := fake.recordedUploads(); len(uploads) != 0 {
		testContext.Errorf("uploads = %d, want 0: the repository is not the session's project", len(uploads))
	}
	refs := attachedRefsOf(testContext, fake)
	if len(refs) != 1 || refs[0]["path"] != "docs/notes.md" {
		testContext.Errorf("refs = %v, want the notes.md ref still attached", refs)
	}
	if !strings.Contains(pluginLog, "untrusted_root=1") {
		testContext.Errorf("summary line must name untrusted_root=1:\n%s", pluginLog)
	}
}

func TestPersistUploadsAfterIngestAndBeforeThePatch(testContext *testing.T) {
	workspace, repository, _, notesPath, _ := documentRepository(testContext)
	transcriptPath := documentTranscript(testContext, workspace, notesPath)
	fake := &uploadFakeServer{}
	runPersistWithCwd(testContext, fake, transcriptPath, repository)

	positionOf := func(eventText string) int {
		for eventIndex, recordedEvent := range fake.recordedEvents() {
			if recordedEvent == eventText {
				return eventIndex
			}
		}
		return -1
	}
	ingestPosition := positionOf("POST /api/v1/ingest")
	uploadPosition := positionOf("POST /api/v1/upload")
	patchPosition := positionOf("PATCH /api/v1/records/4242")
	if ingestPosition < 0 || uploadPosition < 0 || patchPosition < 0 {
		testContext.Fatalf("missing request in %v", fake.recordedEvents())
	}
	if !(ingestPosition < uploadPosition && uploadPosition < patchPosition) {
		testContext.Errorf("order = ingest@%d upload@%d patch@%d, want ingest < upload < patch (%v)",
			ingestPosition, uploadPosition, patchPosition, fake.recordedEvents())
	}
}

func TestReconciliationUploadsNothing(testContext *testing.T) {
	shortenRetryBackoffForTest(testContext)
	workspace, _, _, notesPath, _ := documentRepository(testContext)
	transcriptPath := documentTranscript(testContext, workspace, notesPath)
	transcriptBytes, readError := os.ReadFile(transcriptPath)
	if readError != nil {
		testContext.Fatal(readError)
	}
	fake := &uploadFakeServer{}
	memory := startUploadFake(testContext, fake)
	cfg := newReconcileConfig(testContext)
	archivePath := filepath.Join(cfg.archiveDir, sanitize("sess-docs")+".jsonl")
	if writeError := os.WriteFile(archivePath, transcriptBytes, 0o600); writeError != nil {
		testContext.Fatal(writeError)
	}
	if recovered := reconcileSession(context.Background(), cfg, memory, "sess-docs", queueBacklog{}); recovered != 3 {
		testContext.Fatalf("recovered = %d, want 3 (the reconcile path must have run)", recovered)
	}
	if uploads := fake.recordedUploads(); len(uploads) != 0 {
		testContext.Errorf("reconciliation uploaded %d document(s): the file on disk is no longer the file of that turn", len(uploads))
	}
}
