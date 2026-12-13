package client

// session_path_escape_test.go — one domain (F07, 2026-12-13): a session uuid
// placed in a URL PATH is percent-escaped, so "a/b?c" addresses ONE path
// segment instead of a different route plus a query string. The sibling
// ManifestSession / ListChat already escaped; history and clusters did not.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestSessionReadsEscapeTheUUID records the escaped path the server saw.
func TestSessionReadsEscapeTheUUID(testHandle *testing.T) {
	var pathMutex sync.Mutex
	seenEscapedPath := ""
	seenRawQuery := ""
	recorder := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		pathMutex.Lock()
		seenEscapedPath = httpRequest.URL.EscapedPath()
		seenRawQuery = httpRequest.URL.RawQuery
		pathMutex.Unlock()
		_, _ = responseWriter.Write([]byte(`{}`))
	}))
	defer recorder.Close()

	memory := NewMemory("test-key", WithURL(recorder.URL))
	const hostileUUID = "a/b?c=d"
	testCases := []struct {
		name      string
		call      func() error
		wantPath  string
		wantQuery string
	}{
		{"GetSessionHistory", func() error {
			_, callError := memory.GetSessionHistory(context.Background(), hostileUUID, 0, 0)
			return callError
		}, "/api/v1/sessions/a%2Fb%3Fc=d/history", "limit=0&offset=0"},
		{"GetSessionClusters", func() error {
			_, callError := memory.GetSessionClusters(context.Background(), hostileUUID, 0, 0)
			return callError
		}, "/api/v1/sessions/a%2Fb%3Fc=d/clusters", ""},
	}
	for _, testCase := range testCases {
		if callError := testCase.call(); callError != nil {
			testHandle.Fatalf("%s: %v", testCase.name, callError)
		}
		pathMutex.Lock()
		gotPath, gotQuery := seenEscapedPath, seenRawQuery
		pathMutex.Unlock()
		if gotPath != testCase.wantPath {
			testHandle.Errorf("%s: path = %q, want %q", testCase.name, gotPath, testCase.wantPath)
		}
		if gotQuery != testCase.wantQuery {
			testHandle.Errorf("%s: query = %q, want %q (the uuid must not leak into the query)",
				testCase.name, gotQuery, testCase.wantQuery)
		}
	}
}
