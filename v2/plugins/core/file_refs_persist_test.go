package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// file_refs_persist_test.go — o lado de escrita ponta a ponta: o Stop hook contra um
// servidor falso que aceita sessão, ingest e PATCH, e registra cada PATCH recebido.

// recordedPatch is one PATCH /api/v1/records/{id} the fake server received.
type recordedPatch struct {
	path     string
	metadata string // the "metadata" field exactly as sent: a JSON STRING
}

// refsFakeServer is a session-first AnhurDB with switchable failure modes.
type refsFakeServer struct {
	mutex         sync.Mutex
	ingestStatus  int // 0 = accept
	patchStatus   int // 0 = accept
	patches       []recordedPatch
	ingestedCount int
	// onPatch, when set, runs at the moment a PATCH arrives (before it is answered), so a
	// test can observe what the plugin had already written to disk by then.
	onPatch func()
}

func (fake *refsFakeServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/sessions", func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		var payload map[string]interface{}
		_ = json.NewDecoder(httpRequest.Body).Decode(&payload)
		_ = json.NewEncoder(responseWriter).Encode(map[string]interface{}{"session_id": payload["session_id"]})
	})
	mux.HandleFunc("/api/v1/ingest", func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		fake.mutex.Lock()
		status := fake.ingestStatus
		fake.ingestedCount++
		fake.mutex.Unlock()
		if status != 0 {
			http.Error(responseWriter, `{"error":"refused"}`, status)
			return
		}
		_ = json.NewEncoder(responseWriter).Encode(map[string]interface{}{"session_id": "s", "id": 4242})
	})
	mux.HandleFunc("/api/v1/records/", func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		if httpRequest.Method != http.MethodPatch {
			http.NotFound(responseWriter, httpRequest)
			return
		}
		var payload map[string]interface{}
		_ = json.NewDecoder(httpRequest.Body).Decode(&payload)
		metadata, _ := payload["metadata"].(string)
		fake.mutex.Lock()
		fake.patches = append(fake.patches, recordedPatch{path: httpRequest.URL.Path, metadata: metadata})
		status := fake.patchStatus
		patchObserver := fake.onPatch
		fake.mutex.Unlock()
		if patchObserver != nil {
			patchObserver()
		}
		if status != 0 {
			http.Error(responseWriter, `{"error":"patch failed"}`, status)
			return
		}
		_, _ = responseWriter.Write([]byte(`{"status":"ok"}`))
	})
	return mux
}

func (fake *refsFakeServer) recordedPatches() []recordedPatch {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return append([]recordedPatch{}, fake.patches...)
}

// editedRepository lays down a repository with one edited file and a transcript whose
// last turn edited it. It returns the transcript path and the file's content.
func editedRepository(testContext *testing.T, editTool string) (transcriptPath string, repository string, fileContent string) {
	testContext.Helper()
	workspace := resolvedTempDir(testContext)
	repository = filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	fileContent = "package main // edited"
	editedFile := filepath.Join(repository, "src", "main.go")
	writeTestFile(testContext, editedFile, fileContent)
	userLine, _ := json.Marshal(map[string]interface{}{"type": "user", "message": map[string]interface{}{"content": "please fix main"}})
	assistantText, _ := json.Marshal(map[string]interface{}{"type": "assistant",
		"message": map[string]interface{}{"content": []map[string]interface{}{{"type": "text", "text": "fixing it now"}}}})
	transcriptPath = filepath.Join(workspace, "transcript.jsonl")
	transcriptBody := strings.Join([]string{string(userLine), string(assistantText),
		assistantToolLine(testContext, editTool, map[string]interface{}{"file_path": editedFile})}, "\n") + "\n"
	if writeError := os.WriteFile(transcriptPath, []byte(transcriptBody), 0o600); writeError != nil {
		testContext.Fatalf("writing transcript: %v", writeError)
	}
	return transcriptPath, repository, fileContent
}

func runPersistForTest(testContext *testing.T, fake *refsFakeServer, transcriptPath string) (config, string) {
	testContext.Helper()
	shortenRetryBackoffForTest(testContext)
	server := httptest.NewServer(fake.handler())
	testContext.Cleanup(server.Close)
	cfg := newReconcileConfig(testContext)
	persistHookInput(context.Background(), cfg, newReconcileMemory(testContext, server.URL),
		hookInput{SessionID: "sess-refs", TranscriptPath: transcriptPath})
	return cfg, readPluginLog(testContext, cfg)
}

func TestPersistAttachesFileRefsAfterIngest(testContext *testing.T) {
	transcriptPath, repository, fileContent := editedRepository(testContext, "Edit")
	fake := &refsFakeServer{}
	_, pluginLog := runPersistForTest(testContext, fake, transcriptPath)

	patches := fake.recordedPatches()
	if len(patches) != 1 {
		testContext.Fatalf("PATCH requests = %d, want 1\n%s", len(patches), pluginLog)
	}
	if patches[0].path != "/api/v1/records/4242" {
		testContext.Errorf("PATCH path = %q, want the id of the record ingest created", patches[0].path)
	}
	var decodedMetadata struct {
		FileRefs []fileRef `json:"file_refs"`
	}
	if decodeError := json.Unmarshal([]byte(patches[0].metadata), &decodedMetadata); decodeError != nil {
		testContext.Fatalf("metadata is not a JSON string holding an object: %v (%q)", decodeError, patches[0].metadata)
	}
	wantRef := fileRef{Root: repository, Path: "src/main.go", SHA256: hexSHA256Of(fileContent)}
	if len(decodedMetadata.FileRefs) != 1 || decodedMetadata.FileRefs[0] != wantRef {
		testContext.Errorf("file_refs = %+v, want [%+v]", decodedMetadata.FileRefs, wantRef)
	}
	if !strings.Contains(pluginLog, "file-refs: attached 1 ref(s) to record #4242 (session=sess-refs)") {
		testContext.Errorf("log lacks the attach line:\n%s", pluginLog)
	}
}

func TestPersistWithoutEditsSendsNoPatch(testContext *testing.T) {
	transcriptPath, _, _ := editedRepository(testContext, "Read")
	fake := &refsFakeServer{}
	runPersistForTest(testContext, fake, transcriptPath)
	if patches := fake.recordedPatches(); len(patches) != 0 {
		testContext.Errorf("a turn with no edits sent %d PATCH request(s)", len(patches))
	}
}

func TestPersistQueuedChunkGetsNoFileRefs(testContext *testing.T) {
	transcriptPath, _, _ := editedRepository(testContext, "Edit")
	fake := &refsFakeServer{ingestStatus: http.StatusBadRequest}
	cfg, _ := runPersistForTest(testContext, fake, transcriptPath)

	if patches := fake.recordedPatches(); len(patches) != 0 {
		testContext.Errorf("a chunk that went to the queue got %d PATCH request(s): its hash would be stale by drain time", len(patches))
	}
	store, storeError := queueStoreFor(cfg)
	if storeError != nil {
		testContext.Fatal(storeError)
	}
	pendingItems, _ := store.ListPending()
	if len(pendingItems) != 1 {
		testContext.Errorf("pending = %d, want the chunk queued", len(pendingItems))
	}
}

func TestPatchFailureNeitherQueuesNorFailsPersist(testContext *testing.T) {
	transcriptPath, _, _ := editedRepository(testContext, "Write")
	fake := &refsFakeServer{patchStatus: http.StatusInternalServerError}
	cfg, pluginLog := runPersistForTest(testContext, fake, transcriptPath)

	if patches := fake.recordedPatches(); len(patches) != maxDeliveryAttempts {
		testContext.Errorf("PATCH attempts = %d, want %d (deliverWithRetry)", len(patches), maxDeliveryAttempts)
	}
	if !strings.Contains(pluginLog, "file-refs: NOT attached to record #4242 after 3 attempt(s)") {
		testContext.Errorf("log lacks the NOT attached line:\n%s", pluginLog)
	}
	store, storeError := queueStoreFor(cfg)
	if storeError != nil {
		testContext.Fatal(storeError)
	}
	if pendingItems, _ := store.ListPending(); len(pendingItems) != 0 {
		testContext.Errorf("a PATCH failure queued %d chunk(s); the chunk was already delivered", len(pendingItems))
	}
	if !strings.Contains(pluginLog, "deliver: session=sess-refs chunks=1 sent=1 queued=0") {
		testContext.Errorf("the chunk must still count as sent:\n%s", pluginLog)
	}
	if confirmed := readCursor(confirmedCursorPath(cfg, "sess-refs")); confirmed != 3 {
		testContext.Errorf("confirmed cursor = %d, want 3: the delivery was confirmed", confirmed)
	}
}

func TestReconciliationSendsNoFileRefs(testContext *testing.T) {
	shortenRetryBackoffForTest(testContext)
	transcriptPath, _, _ := editedRepository(testContext, "Edit")
	transcriptBytes, readError := os.ReadFile(transcriptPath)
	if readError != nil {
		testContext.Fatal(readError)
	}
	fake := &refsFakeServer{}
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	cfg := newReconcileConfig(testContext)
	archivePath := filepath.Join(cfg.archiveDir, sanitize("sess-refs")+".jsonl")
	if writeError := os.WriteFile(archivePath, transcriptBytes, 0o600); writeError != nil {
		testContext.Fatal(writeError)
	}
	recovered := reconcileSession(context.Background(), cfg, newReconcileMemory(testContext, server.URL), "sess-refs", queueBacklog{})
	if recovered != 3 {
		testContext.Fatalf("recovered = %d, want 3 lines (the reconcile path must have run)", recovered)
	}
	if fake.ingestedCount == 0 {
		testContext.Fatal("reconciliation never reached ingest: the test proves nothing")
	}
	if patches := fake.recordedPatches(); len(patches) != 0 {
		testContext.Errorf("reconciliation sent %d PATCH request(s): the file state at replay time is the WRONG state", len(patches))
	}
}
