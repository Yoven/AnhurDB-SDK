package client

// session_state_race_test.go — one domain (F04, 2026-12-13): the Memory doc
// says "safe for concurrent use", so its session state must survive concurrent
// NewSession / OpenSession / CreateSession / SessionID / String / Add /
// SearchSession. This test only proves something under `go test -race`: the
// race detector fails it when any of those touches sessionUUID or
// sessionRegistered without the lock.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// TestSessionStateIsRaceFree hammers every reader and writer of the session
// state from parallel goroutines against a fake server that accepts them all.
func TestSessionStateIsRaceFree(testHandle *testing.T) {
	fakeServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		responseWriter.Header().Set("Content-Type", "application/json")
		switch httpRequest.URL.Path {
		case "/api/v1/sessions":
			var requestBody map[string]interface{}
			_ = json.NewDecoder(httpRequest.Body).Decode(&requestBody)
			sessionID, _ := requestBody["session_id"].(string)
			if sessionID == "" {
				sessionID = "server-generated"
			}
			_ = json.NewEncoder(responseWriter).Encode(map[string]string{"session_id": sessionID})
		case "/api/v1/ingest":
			_, _ = responseWriter.Write([]byte(`{"id":1,"records":[{"id":1,"type":"episodic"}]}`))
		default:
			_, _ = responseWriter.Write([]byte(`{"results":[]}`))
		}
	}))
	defer fakeServer.Close()

	memory := NewMemory("test-key", WithURL(fakeServer.URL))
	backgroundContext := context.Background()
	const workersPerOperation = 8
	operations := []func(){
		func() { memory.NewSession() },
		func() { _ = memory.SessionID() },
		func() { _ = memory.String() },
		func() { _, _ = memory.OpenSession(backgroundContext) },
		func() { _, _ = memory.CreateSession(backgroundContext) },
		func() { _, _ = memory.Add(backgroundContext, "hello") },
		func() { _, _ = memory.SearchSession(backgroundContext, "", "hello") },
	}
	var waitGroup sync.WaitGroup
	for _, operation := range operations {
		for workerIndex := 0; workerIndex < workersPerOperation; workerIndex++ {
			waitGroup.Add(1)
			go func(runOperation func()) {
				defer waitGroup.Done()
				runOperation()
			}(operation)
		}
	}
	waitGroup.Wait()

	// After the storm the state must still be coherent: a registered session
	// is never empty.
	registeredSession, registered := memory.currentSession()
	if registered && registeredSession == "" {
		testHandle.Error("a registered session with an empty id")
	}
}
