package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// turn_recall_file_refs_test.go — o recall por turno ponta a ponta com a verificação de
// validade: busca falsa + consulta falsa dos episódicos-pai + arquivos reais em disco.

// refsRecallServer answers /api/v1/search with a canned body and /api/v1/query with
// canned episodic records, recording every query request it receives.
type refsRecallServer struct {
	searchBody   string
	queryRecords []map[string]interface{}
	queryDelay   time.Duration
	// workingDirectory is sent as the hook's cwd: only refs whose root is tied to it
	// are checked on disk (trustsRoot). Empty means "unknown".
	workingDirectory string

	mutex       sync.Mutex
	queryBodies []map[string]interface{}
}

func (fake *refsRecallServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/search", func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		_, _ = responseWriter.Write([]byte(fake.searchBody))
	})
	mux.HandleFunc("/api/v1/query", func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		var requestBody map[string]interface{}
		_ = json.NewDecoder(httpRequest.Body).Decode(&requestBody)
		fake.mutex.Lock()
		fake.queryBodies = append(fake.queryBodies, requestBody)
		fake.mutex.Unlock()
		if fake.queryDelay > 0 {
			select {
			case <-time.After(fake.queryDelay):
			case <-httpRequest.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(responseWriter).Encode(map[string]interface{}{"records": fake.queryRecords, "count": len(fake.queryRecords)})
	})
	return mux
}

func (fake *refsRecallServer) recordedQueries() []map[string]interface{} {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return append([]map[string]interface{}{}, fake.queryBodies...)
}

// metadataWithRefs encodes refs the way the server stores them: a JSON object as a STRING.
func metadataWithRefs(testContext *testing.T, refs ...fileRef) string {
	testContext.Helper()
	encoded, marshalError := json.Marshal(map[string]interface{}{"other_key": 1, fileRefsMetadataKey: refs})
	if marshalError != nil {
		testContext.Fatal(marshalError)
	}
	return string(encoded)
}

// searchBodyWith wraps one hit in the search response envelope.
func searchBodyWith(testContext *testing.T, record map[string]interface{}) string {
	testContext.Helper()
	encoded, marshalError := json.Marshal(map[string]interface{}{
		"results":   []map[string]interface{}{{"record": record, "similarity": 0.9}},
		"retrieval": map[string]interface{}{"mode": "balanced"},
	})
	if marshalError != nil {
		testContext.Fatal(marshalError)
	}
	return string(encoded)
}

// runRefsRecall runs the hook once and returns the injected block text ("" when none).
func runRefsRecall(testContext *testing.T, fake *refsRecallServer, limits turnRecallLimits) (string, string) {
	testContext.Helper()
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	cfg := newTestConfig(testContext)
	cfg.container = "test-container"
	var stdoutBuffer bytes.Buffer
	encodedInput, _ := json.Marshal(map[string]string{
		"session_id": "sess-refs-recall", "prompt": "why does the main package fail to compile now",
		"hook_event_name": "UserPromptSubmit", "cwd": fake.workingDirectory,
	})
	cmdTurnRecall(context.Background(), cfg, newTestMemory(testContext, server.URL),
		strings.NewReader(string(encodedInput)), &stdoutBuffer, limits)
	pluginLog := readPluginLog(testContext, cfg)
	if stdoutBuffer.Len() == 0 {
		return "", pluginLog
	}
	var decoded struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if decodeError := json.Unmarshal(stdoutBuffer.Bytes(), &decoded); decodeError != nil {
		testContext.Fatalf("stdout is not the hook JSON: %v", decodeError)
	}
	return decoded.HookSpecificOutput.AdditionalContext, pluginLog
}

func TestTurnRecallFlagsOnlyTheSatellitesOwnParent(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	sessionOneFile := filepath.Join(workspace, "repo-one", "s1_file.go")
	sessionTwoFile := filepath.Join(workspace, "repo-two", "s2_file.go")
	writeTestFile(testContext, sessionOneFile, "package one // modified after the memory")
	writeTestFile(testContext, sessionTwoFile, "package two // ALSO modified after the memory")
	sessionOneRef := fileRef{Root: filepath.Join(workspace, "repo-one"), Path: "s1_file.go", SHA256: hexSHA256Of("package one // original")}
	sessionTwoRef := fileRef{Root: filepath.Join(workspace, "repo-two"), Path: "s2_file.go", SHA256: hexSHA256Of("package two // original")}

	fake := &refsRecallServer{
		searchBody: searchBodyWith(testContext, map[string]interface{}{
			"id": 100, "uuid": "S1", "type": "fact", "summary": "main.go fails because of the import cycle",
			"related_ids": []int{10, 20, 30},
		}),
		queryRecords: []map[string]interface{}{
			{"id": 10, "uuid": "S1", "type": "episodic", "metadata": metadataWithRefs(testContext, sessionOneRef)},
			{"id": 20, "uuid": "S2", "type": "episodic", "metadata": metadataWithRefs(testContext, sessionTwoRef)},
		},
	}
	fake.workingDirectory = workspace
	block, pluginLog := runRefsRecall(testContext, fake, testTurnLimits(2*time.Second))

	if !strings.Contains(block, "⚠ edited when this was written, differs on disk now: s1_file.go") {
		testContext.Errorf("the S1 parent's file must be flagged:\n%s", block)
	}
	if strings.Contains(block, "s2_file.go") {
		testContext.Errorf("an episodic of ANOTHER session must not flag this memory:\n%s", block)
	}
	if !strings.Contains(block, "A ⚠ note names files") {
		testContext.Errorf("the header must explain the ⚠ marker:\n%s", block)
	}
	queries := fake.recordedQueries()
	if len(queries) != 1 {
		testContext.Fatalf("query requests = %d, want exactly 1", len(queries))
	}
	filters, _ := queries[0]["filters"].(map[string]interface{})
	idFilter, _ := filters["id"].(map[string]interface{})
	typeFilter, _ := filters["type"].(map[string]interface{})
	pagination, _ := queries[0]["pagination"].(map[string]interface{})
	if got, _ := json.Marshal(idFilter["$in"]); string(got) != "[10,20,30]" {
		testContext.Errorf("id $in = %s, want [10,20,30]", got)
	}
	if typeFilter["$eq"] != "episodic" {
		testContext.Errorf("type $eq = %v, want episodic", typeFilter["$eq"])
	}
	if pagination["limit"] != float64(3) {
		testContext.Errorf("limit = %v, want 3 (explicit: the server default is 50)", pagination["limit"])
	}
	if !strings.Contains(pluginLog, "turn-recall: file-refs candidates=1 with_refs=1 flagged=1 unverifiable_refs=0 lookup=") {
		testContext.Errorf("stats line missing or wrong:\n%s", pluginLog)
	}
}

func TestTurnRecallLookupSlowerThanBudgetFailsOpen(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	writeTestFile(testContext, filepath.Join(workspace, "repo", "late.go"), "changed")
	ref := fileRef{Root: filepath.Join(workspace, "repo"), Path: "late.go", SHA256: hexSHA256Of("original")}
	fake := &refsRecallServer{
		searchBody: searchBodyWith(testContext, map[string]interface{}{
			"id": 100, "uuid": "S1", "type": "decision", "summary": "late.go must keep the old signature", "related_ids": []int{10},
		}),
		queryRecords: []map[string]interface{}{{"id": 10, "uuid": "S1", "type": "episodic", "metadata": metadataWithRefs(testContext, ref)}},
		queryDelay:   2 * time.Second,
	}
	limits := testTurnLimits(2 * time.Second)
	limits.fileRefLookupBudget = 150 * time.Millisecond

	startedAt := time.Now()
	fake.workingDirectory = workspace
	block, pluginLog := runRefsRecall(testContext, fake, limits)
	if elapsed := time.Since(startedAt); elapsed > 1500*time.Millisecond {
		testContext.Errorf("hook took %s: the lookup budget did not bound it", elapsed)
	}
	if !strings.Contains(block, "late.go must keep the old signature") {
		testContext.Errorf("the memory itself must still be injected:\n%s", block)
	}
	if strings.Contains(block, "⚠") {
		testContext.Errorf("no warning can be rendered without the lookup:\n%s", block)
	}
	if !strings.Contains(pluginLog, "lookup=failed") {
		testContext.Errorf("stats line must say lookup=failed:\n%s", pluginLog)
	}
}

func TestTurnRecallSummaryTypesNeverQuery(testContext *testing.T) {
	for _, summaryType := range []string{"consolidated", "hub", "router"} {
		testContext.Run(summaryType, func(subTest *testing.T) {
			fake := &refsRecallServer{searchBody: searchBodyWith(subTest, map[string]interface{}{
				"id": 100, "uuid": "S1", "type": summaryType, "summary": "a summary of many chunks", "related_ids": []int{10, 11},
			})}
			block, pluginLog := runRefsRecall(subTest, fake, testTurnLimits(2*time.Second))
			if !strings.Contains(block, "a summary of many chunks") || strings.Contains(block, "⚠") {
				subTest.Errorf("block:\n%s", block)
			}
			if queries := fake.recordedQueries(); len(queries) != 0 {
				subTest.Errorf("a %s hit triggered %d query request(s), want 0", summaryType, len(queries))
			}
			if !strings.Contains(pluginLog, "candidates=1 with_refs=0 flagged=0 unverifiable_refs=0 lookup=skipped") {
				subTest.Errorf("stats line:\n%s", pluginLog)
			}
		})
	}
}

func TestTurnRecallEpisodicReadsItsOwnMetadataWithoutQuery(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	writeTestFile(testContext, filepath.Join(workspace, "repo", "own.go"), "changed")
	writeTestFile(testContext, filepath.Join(workspace, "repo", "fine.go"), "same")
	staleRef := fileRef{Root: filepath.Join(workspace, "repo"), Path: "own.go", SHA256: hexSHA256Of("original")}
	removedRef := fileRef{Root: filepath.Join(workspace, "repo"), Path: "deleted.go", SHA256: hexSHA256Of("original")}
	fineRef := fileRef{Root: filepath.Join(workspace, "repo"), Path: "fine.go", SHA256: hexSHA256Of("same")}
	fake := &refsRecallServer{searchBody: searchBodyWith(testContext, map[string]interface{}{
		"id": 100, "uuid": "S1", "type": "episodic", "summary": "conversation excerpt about own.go",
		"related_ids": []int{10}, "metadata": metadataWithRefs(testContext, staleRef, fineRef, removedRef),
	})}
	fake.workingDirectory = workspace
	block, pluginLog := runRefsRecall(testContext, fake, testTurnLimits(2*time.Second))
	if !strings.Contains(block, "differs on disk now: own.go, deleted.go (removed)") {
		testContext.Errorf("changed and removed files must both be named, fine.go must not:\n%s", block)
	}
	if strings.Contains(block, "fine.go") {
		testContext.Errorf("an unchanged file must not be named:\n%s", block)
	}
	if queries := fake.recordedQueries(); len(queries) != 0 {
		testContext.Errorf("an episodic hit must not query (%d request(s))", len(queries))
	}
	if !strings.Contains(pluginLog, "candidates=1 with_refs=1 flagged=1 unverifiable_refs=0 lookup=skipped") {
		testContext.Errorf("stats line:\n%s", pluginLog)
	}
}

// A satellite whose parent holds NO stale files, and a record with no related ids at all,
// must come out byte-clean: no warning, no header note.
func TestTurnRecallUnchangedFilesRenderNoWarning(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	writeTestFile(testContext, filepath.Join(workspace, "repo", "same.go"), "same")
	ref := fileRef{Root: filepath.Join(workspace, "repo"), Path: "same.go", SHA256: hexSHA256Of("same")}
	fake := &refsRecallServer{
		searchBody: searchBodyWith(testContext, map[string]interface{}{
			"id": 100, "uuid": "S1", "type": "fact", "summary": "same.go is untouched", "related_ids": []int{10},
		}),
		queryRecords: []map[string]interface{}{{"id": 10, "uuid": "S1", "type": "episodic", "metadata": metadataWithRefs(testContext, ref)}},
	}
	fake.workingDirectory = workspace
	block, _ := runRefsRecall(testContext, fake, testTurnLimits(2*time.Second))
	if strings.Contains(block, "⚠") || !strings.Contains(block, "same.go is untouched") {
		testContext.Errorf("block:\n%s", block)
	}
}
