package client

// search_temporal_test.go — one domain (F05, 2026-12-13): WithAsOf / WithSince
// / WithUntil on Search and SearchSession reach POST /api/v1/search as as_of /
// since / until. Before this batch the options compiled, were accepted, and
// were thrown away: the server answered 200 with an unfiltered result that the
// caller read as "filtered".

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// newSearchBodyRecorder serves an empty search answer and records the last
// JSON body it received.
func newSearchBodyRecorder(testHandle *testing.T) (*httptest.Server, func() map[string]interface{}, *atomic.Int64) {
	testHandle.Helper()
	var lastBody atomic.Value
	var requestCount atomic.Int64
	recorder := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		requestCount.Add(1)
		var decodedBody map[string]interface{}
		_ = json.NewDecoder(httpRequest.Body).Decode(&decodedBody)
		lastBody.Store(decodedBody)
		responseWriter.Header().Set("Content-Type", "application/json")
		_, _ = responseWriter.Write([]byte(`{"results":[]}`))
	}))
	testHandle.Cleanup(recorder.Close)
	readLastBody := func() map[string]interface{} {
		storedBody, _ := lastBody.Load().(map[string]interface{})
		return storedBody
	}
	return recorder, readLastBody, &requestCount
}

// TestSearchSendsTemporalFilters checks the three keys on both entry points.
func TestSearchSendsTemporalFilters(testHandle *testing.T) {
	recorder, readLastBody, _ := newSearchBodyRecorder(testHandle)
	memory := NewMemory("test-key", WithURL(recorder.URL))
	backgroundContext := context.Background()

	testCases := []struct {
		name     string
		search   func() error
		wantKeys map[string]string
		noKeys   []string
	}{
		{"Search as_of", func() error {
			_, searchError := memory.Search(backgroundContext, "q", SessionsAll(), WithAsOf("2026-03-15T12:00:00Z"))
			return searchError
		}, map[string]string{"as_of": "2026-03-15T12:00:00Z"}, []string{"since", "until"}},
		{"Search window", func() error {
			_, searchError := memory.Search(backgroundContext, "q", SessionsAll(),
				WithSince("2026-01-01T00:00:00Z"), WithUntil("2026-02-01T00:00:00Z"))
			return searchError
		}, map[string]string{"since": "2026-01-01T00:00:00Z", "until": "2026-02-01T00:00:00Z"}, []string{"as_of"}},
		{"SearchSession since", func() error {
			_, searchError := memory.SearchSession(backgroundContext, "chat-1", "q", WithSince("2026-01-01T00:00:00Z"))
			return searchError
		}, map[string]string{"since": "2026-01-01T00:00:00Z"}, []string{"as_of", "until"}},
		{"Search without temporal options", func() error {
			_, searchError := memory.Search(backgroundContext, "q", SessionsAll())
			return searchError
		}, map[string]string{}, []string{"as_of", "since", "until"}},
	}
	for _, testCase := range testCases {
		if searchError := testCase.search(); searchError != nil {
			testHandle.Fatalf("%s: %v", testCase.name, searchError)
		}
		sentBody := readLastBody()
		for wantKey, wantValue := range testCase.wantKeys {
			if sentBody[wantKey] != wantValue {
				testHandle.Errorf("%s: body[%q] = %v, want %q", testCase.name, wantKey, sentBody[wantKey], wantValue)
			}
		}
		for _, absentKey := range testCase.noKeys {
			if _, present := sentBody[absentKey]; present {
				testHandle.Errorf("%s: body carries %q, which the caller never set", testCase.name, absentKey)
			}
		}
	}
}

// TestSearchRefusesAsOfWithAWindow: as_of is a snapshot instant, since/until a
// range; the server rejects the mix with 400, so the SDK refuses it locally.
func TestSearchRefusesAsOfWithAWindow(testHandle *testing.T) {
	recorder, _, requestCount := newSearchBodyRecorder(testHandle)
	memory := NewMemory("test-key", WithURL(recorder.URL))
	backgroundContext := context.Background()

	_, mixedSince := memory.Search(backgroundContext, "q", SessionsAll(),
		WithAsOf("2026-03-15T12:00:00Z"), WithSince("2026-01-01T00:00:00Z"))
	assertLocalValidationError(testHandle, mixedSince, "INVALID_PARAM: Search: as_of cannot be combined with since or until")

	_, mixedUntil := memory.SearchSession(backgroundContext, "chat-1", "q",
		WithAsOf("2026-03-15T12:00:00Z"), WithUntil("2026-04-01T00:00:00Z"))
	assertLocalValidationError(testHandle, mixedUntil, "INVALID_PARAM: Search: as_of cannot be combined with since or until")

	if requestCount.Load() != 0 {
		testHandle.Error("the refused combination reached the server")
	}
}
