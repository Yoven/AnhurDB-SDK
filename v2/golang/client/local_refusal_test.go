package client

// local_refusal_test.go — one domain (F03, 2026-12-13): every argument the SDK
// refuses BEFORE a request leaves is the contract's invalid_request error —
// *APIError, status 400, Kind() invalid_request, Retryable() false — and the
// refusal never reaches the server. Before this batch these sites returned bare
// fmt.Errorf values (or bare sentinels) with no Kind and no Retryable, so a
// caller's "is retrying worth it?" branch could not fire on them.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// localRefusalCase is one public call that must be refused locally.
type localRefusalCase struct {
	name        string
	call        func(ctx context.Context, memory *Memory) error
	wantMessage string
	// wantEmptyInput marks the sites that used to return the bare ErrEmptyInput:
	// errors.Is(err, ErrEmptyInput) must keep working for existing callers.
	wantEmptyInput bool
}

// localRefusalCases lists every converted site with its exact message.
func localRefusalCases() []localRefusalCase {
	return []localRefusalCase{
		{"Add empty text", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Add(ctx, "", WithSessionID("s1"))
			return callError
		}, "INVALID_PARAM: Add: text must not be empty", true},
		{"Add without an open session", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Add(ctx, "hello")
			return callError
		}, "INVALID_PARAM: Add: session_id is required — create a session first (POST /api/v1/sessions)", false},
		{"Add records path without an open session", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Add(ctx, "hello", WithMode("regular"))
			return callError
		}, "INVALID_PARAM: Add: session_id is required — create a session first (POST /api/v1/sessions)", false},
		{"Create empty session", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Create(ctx, "", "content")
			return callError
		}, "INVALID_PARAM: Create: sessionUUID is required", false},
		{"Create empty content", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Create(ctx, "s1", "")
			return callError
		}, "INVALID_PARAM: Create: content must not be empty", true},
		{"Get non-positive id", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Get(ctx, 0)
			return callError
		}, "INVALID_PARAM: Get: recordID must be > 0, got 0", false},
		{"GetGrounding non-positive id", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.GetGrounding(ctx, -3, 0)
			return callError
		}, "INVALID_PARAM: GetGrounding: recordID must be > 0, got -3", false},
		{"Update with score", func(ctx context.Context, memory *Memory) error {
			return memory.Update(ctx, 42, map[string]interface{}{"score": 8})
		}, "INVALID_PARAM: Update: cannot change score — PATCH /api/v1/records/{id} has no score " +
			"field and drops the key while answering 200; use SetScore(ctx, recordID, score)", false},
		{"SetScore out of range", func(ctx context.Context, memory *Memory) error {
			return memory.SetScore(ctx, 42, 11)
		}, "INVALID_PARAM: SetScore: score must be between 1 and 10, got 11", false},
		{"UploadFile chat without session", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.UploadFile(ctx, "a.txt", []byte("hi"), "", 7, WithUploadMode("chat"))
			return callError
		}, "INVALID_PARAM: UploadFile: session_id is required — create a session first (POST /api/v1/sessions)", false},
		{"UploadFile chat without episodic", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.UploadFile(ctx, "a.txt", []byte("hi"), "s1", 0)
			return callError
		}, "INVALID_PARAM: UploadFile: linked_episodic_id is required for chat uploads — attach the file to the episodic turn", false},
		{"ManifestSession empty uuid", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.ManifestSession(ctx, "", "", 0, 0)
			return callError
		}, "INVALID_PARAM: ManifestSession: sessionUUID is required", false},
		{"ListChat empty uuid", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.ListChat(ctx, "", nil, "")
			return callError
		}, "INVALID_PARAM: ListChat: sessionUUID is required", false},
		{"AppendMainIDs non-positive id", func(ctx context.Context, memory *Memory) error {
			return memory.AppendMainIDs(ctx, 0, []int64{1})
		}, "INVALID_PARAM: AppendMainIDs: recordID must be > 0, got 0", false},
		{"AppendRelatedIDs non-positive id", func(ctx context.Context, memory *Memory) error {
			return memory.AppendRelatedIDs(ctx, 0, []int64{1})
		}, "INVALID_PARAM: AppendRelatedIDs: recordID must be > 0, got 0", false},
		{"LinkConsolidated non-positive parent", func(ctx context.Context, memory *Memory) error {
			return memory.LinkConsolidated(ctx, []int64{1}, 0)
		}, "INVALID_PARAM: LinkConsolidated: consolidateID must be > 0, got 0", false},
		{"Search empty query", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.Search(ctx, "", SessionsAll())
			return callError
		}, "INVALID_PARAM: Search: query must not be empty", true},
		{"SearchByType empty type", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.SearchByType(ctx, "", SessionsAll(), 10)
			return callError
		}, "INVALID_PARAM: SearchByType: memType must not be empty", true},
		{"SmartSearch empty query", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.SmartSearch(ctx, "", SessionsAll(), 10)
			return callError
		}, "INVALID_PARAM: SmartSearch: query must not be empty", true},
		{"GetSessionHistory empty uuid", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.GetSessionHistory(ctx, " ", 0, 0)
			return callError
		}, "INVALID_PARAM: GetSessionHistory: sessionUUID is required", false},
		{"GetSessionClusters empty uuid", func(ctx context.Context, memory *Memory) error {
			_, callError := memory.GetSessionClusters(ctx, "", 0, 0)
			return callError
		}, "INVALID_PARAM: GetSessionClusters: sessionUUID is required", false},
	}
}

// TestLocalArgumentRefusalsFollowTheContract runs every case against a server
// that counts requests: a refusal that reaches it is a failure on its own.
func TestLocalArgumentRefusalsFollowTheContract(testHandle *testing.T) {
	var requestCount atomic.Int64
	countingServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		requestCount.Add(1)
		responseWriter.WriteHeader(http.StatusOK)
	}))
	defer countingServer.Close()

	for _, refusalCase := range localRefusalCases() {
		refusalCase := refusalCase
		testHandle.Run(refusalCase.name, func(subTest *testing.T) {
			requestsBefore := requestCount.Load()
			memory := NewMemory("test-key", WithURL(countingServer.URL))
			refusal := refusalCase.call(context.Background(), memory)
			assertLocalValidationError(subTest, refusal, refusalCase.wantMessage)
			if refusalCase.wantEmptyInput && !errors.Is(refusal, ErrEmptyInput) {
				subTest.Error("errors.Is(err, ErrEmptyInput) must stay true for existing callers")
			}
			if requestCount.Load() != requestsBefore {
				subTest.Error("a local refusal reached the server")
			}
		})
	}
}

// TestEmptyAPIKeyIsATypedRefusal: a Memory built without a usable key answers
// every call with ErrEmptyAPIKey. It stays the same comparable value (== and
// errors.Is keep working) and now also classifies as invalid_request.
func TestEmptyAPIKeyIsATypedRefusal(testHandle *testing.T) {
	_, searchError := NewMemory("").Search(context.Background(), "q", SessionsAll())
	if searchError != ErrEmptyAPIKey || !errors.Is(searchError, ErrEmptyAPIKey) {
		testHandle.Fatalf("want ErrEmptyAPIKey, got %v", searchError)
	}
	assertLocalValidationError(testHandle, searchError, "api_key is required")
}

// TestUnsupportedOptionErrorIsClassified: the option refusal is a local
// invalid_request too, so it exposes the same three contract methods.
func TestUnsupportedOptionErrorIsClassified(testHandle *testing.T) {
	memory := NewMemory("test-key", WithURL("http://127.0.0.1:1"))
	_, smartError := memory.SmartSearch(context.Background(), "q", SessionsAll(), 5, WithSince("2026-01-01T00:00:00Z"))
	var optionError *UnsupportedOptionError
	if !errors.As(smartError, &optionError) {
		testHandle.Fatalf("want *UnsupportedOptionError, got %T (%v)", smartError, smartError)
	}
	var classified interface {
		Kind() ErrorKind
		Retryable() bool
		StatusCode() int
	}
	if !errors.As(smartError, &classified) {
		testHandle.Fatal("*UnsupportedOptionError must expose Kind/Retryable/StatusCode")
	}
	if classified.Kind() != KindInvalidRequest || classified.Retryable() || classified.StatusCode() != 400 {
		testHandle.Errorf("want invalid_request / false / 400, got %s / %v / %d",
			classified.Kind(), classified.Retryable(), classified.StatusCode())
	}
	if !errors.Is(smartError, ErrUnsupportedOption) {
		testHandle.Error("errors.Is(err, ErrUnsupportedOption) must stay true")
	}
}
