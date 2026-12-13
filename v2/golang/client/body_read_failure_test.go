package client

// body_read_failure_test.go — one domain (F09, 2026-12-13): a failure while
// reading the response BODY (the headers already arrived) is still "no usable
// response", so it must be the contract's *TransportError — kind transport for
// a reset, kind timeout for a stall that hits a deadline — never a bare
// fmt.Errorf with no Kind and no Retryable.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newBodyResetServer answers 200 with a Content-Length it never fulfils and
// then drops the connection, so the client sees the reset mid-body.
func newBodyResetServer(testHandle *testing.T) *httptest.Server {
	testHandle.Helper()
	resetServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		hijacker, canHijack := responseWriter.(http.Hijacker)
		if !canHijack {
			testHandle.Error("the test server cannot hijack the connection")
			return
		}
		connection, bufferedWriter, hijackError := hijacker.Hijack()
		if hijackError != nil {
			testHandle.Errorf("hijack: %v", hijackError)
			return
		}
		_, _ = bufferedWriter.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{\"results\":[")
		_ = bufferedWriter.Flush()
		_ = connection.Close()
	}))
	testHandle.Cleanup(resetServer.Close)
	return resetServer
}

// newBodyStallServer sends the headers and a first byte, then stalls until the
// client gives up (or the test ends).
func newBodyStallServer(testHandle *testing.T) *httptest.Server {
	testHandle.Helper()
	releaseServer := make(chan struct{})
	stallServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		responseWriter.Header().Set("Content-Type", "application/json")
		responseWriter.WriteHeader(http.StatusOK)
		_, _ = responseWriter.Write([]byte("{"))
		if flusher, canFlush := responseWriter.(http.Flusher); canFlush {
			flusher.Flush()
		}
		select {
		case <-releaseServer:
		case <-httpRequest.Context().Done():
		}
	}))
	testHandle.Cleanup(func() {
		close(releaseServer)
		stallServer.Close()
	})
	return stallServer
}

// assertTransportKind checks the typed shape of a body-read failure.
func assertTransportKind(testHandle *testing.T, readFailure error, wantKind ErrorKind) {
	testHandle.Helper()
	var transportError *TransportError
	if !errors.As(readFailure, &transportError) {
		testHandle.Fatalf("want *TransportError, got %T (%v)", readFailure, readFailure)
	}
	if transportError.Kind() != wantKind || !transportError.Retryable() || transportError.StatusCode() != 0 {
		testHandle.Errorf("want %s / retryable / status 0, got %s / %v / %d",
			wantKind, transportError.Kind(), transportError.Retryable(), transportError.StatusCode())
	}
	if !strings.HasPrefix(readFailure.Error(), "POST /api/v1/search: ") && !strings.HasPrefix(readFailure.Error(), "GET /api/v1/client/tenants: ") {
		testHandle.Errorf("message %q must name the operation", readFailure.Error())
	}
}

// TestBodyResetIsATransportError: the connection dies mid-body.
func TestBodyResetIsATransportError(testHandle *testing.T) {
	memory := NewMemory("test-key", WithURL(newBodyResetServer(testHandle).URL))
	_, searchError := memory.Search(context.Background(), "q", SessionsAll())
	assertTransportKind(testHandle, searchError, KindTransport)
}

// TestBodyStallUnderClientTimeoutIsATimeout: http.Client.Timeout fires while
// the body is being read.
func TestBodyStallUnderClientTimeoutIsATimeout(testHandle *testing.T) {
	memory := NewMemory("test-key", WithURL(newBodyStallServer(testHandle).URL), WithTimeout(150*time.Millisecond))
	_, searchError := memory.Search(context.Background(), "q", SessionsAll())
	assertTransportKind(testHandle, searchError, KindTimeout)
}

// TestBodyStallUnderCallerDeadlineIsATimeout: the caller's ctx deadline fires
// while the body is being read.
func TestBodyStallUnderCallerDeadlineIsATimeout(testHandle *testing.T) {
	memory := NewMemory("test-key", WithURL(newBodyStallServer(testHandle).URL))
	deadlineContext, cancelDeadline := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelDeadline()
	_, searchError := memory.Search(deadlineContext, "q", SessionsAll())
	assertTransportKind(testHandle, searchError, KindTimeout)
}

// TestClientAPIBodyResetIsATransportError: the ClientAPI transport reads its
// body on its own path (client_key.go send), so it is proved separately.
func TestClientAPIBodyResetIsATransportError(testHandle *testing.T) {
	api := NewClientAPI("client-key", WithURL(newBodyResetServer(testHandle).URL))
	_, listError := api.ListTenants(context.Background())
	assertTransportKind(testHandle, listError, KindTransport)
}
