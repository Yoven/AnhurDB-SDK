package client

// transport_cancel_test.go — one domain (F02, 2026-12-13): a request the CALLER
// cancelled is not a timeout. The caller already knows why it stopped, so the
// error must say "cancelled", must not invite a retry, and must keep
// errors.Is(err, context.Canceled) true. A deadline stays a retryable timeout.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// assertCallerCancellation checks every field the contract pins for a
// caller-cancelled request.
func assertCallerCancellation(testHandle *testing.T, cancelledError error) {
	testHandle.Helper()
	if !errors.Is(cancelledError, context.Canceled) {
		testHandle.Fatalf("errors.Is(err, context.Canceled) = false for %v", cancelledError)
	}
	var transportError *TransportError
	if !errors.As(cancelledError, &transportError) {
		testHandle.Fatalf("want *TransportError, got %T (%v)", cancelledError, cancelledError)
	}
	if transportError.Kind() != KindTransport || transportError.Retryable() || transportError.StatusCode() != 0 {
		testHandle.Errorf("want transport / not retryable / status 0, got %s / %v / %d",
			transportError.Kind(), transportError.Retryable(), transportError.StatusCode())
	}
	message := cancelledError.Error()
	if !strings.Contains(message, "request cancelled by the caller") || strings.Contains(message, "timed out") {
		testHandle.Errorf("message = %q, want it to say the caller cancelled and never 'timed out'", message)
	}
	if errors.Is(cancelledError, ErrConnectionFail) {
		testHandle.Error("a caller cancellation must not claim the server was unreachable")
	}
}

// TestCallerCancellationIsNotATimeout cancels a request that is already in
// flight against a server that never answers, through the production path.
func TestCallerCancellationIsNotATimeout(testHandle *testing.T) {
	releaseServer := make(chan struct{})
	requestArrived := make(chan struct{}, 1)
	hangingServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, httpRequest *http.Request) {
		requestArrived <- struct{}{}
		select {
		case <-releaseServer:
		case <-httpRequest.Context().Done():
		}
	}))
	defer hangingServer.Close()
	defer close(releaseServer)

	memory := NewMemory("test-key", WithURL(hangingServer.URL))
	callerContext, cancelCaller := context.WithCancel(context.Background())
	go func() {
		<-requestArrived
		cancelCaller()
	}()
	_, searchError := memory.Search(callerContext, "anything", SessionsAll())
	assertCallerCancellation(testHandle, searchError)
}

// TestCallerDeadlineStaysATimeout keeps the other half of the rule: a context
// deadline is a retryable timeout, and the server may have processed it.
func TestCallerDeadlineStaysATimeout(testHandle *testing.T) {
	releaseServer := make(chan struct{})
	hangingServer := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, httpRequest *http.Request) {
		select {
		case <-releaseServer:
		case <-httpRequest.Context().Done():
		}
	}))
	defer hangingServer.Close()
	defer close(releaseServer)

	memory := NewMemory("test-key", WithURL(hangingServer.URL))
	deadlineContext, cancelDeadline := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelDeadline()
	_, searchError := memory.Search(deadlineContext, "anything", SessionsAll())
	var transportError *TransportError
	if !errors.As(searchError, &transportError) || transportError.Kind() != KindTimeout || !transportError.Retryable() {
		testHandle.Fatalf("want a retryable timeout *TransportError, got %v", searchError)
	}
	if !errors.Is(searchError, context.DeadlineExceeded) {
		testHandle.Error("errors.Is(err, context.DeadlineExceeded) must stay true")
	}
	if !strings.Contains(searchError.Error(), "timed out") {
		testHandle.Errorf("message = %q, want 'timed out'", searchError.Error())
	}
}

// TestWaitForUploadWrapsCallerCancellation proves WaitForUpload classifies the
// ctx error like WaitForExport does, instead of returning ctx.Err() raw.
func TestWaitForUploadWrapsCallerCancellation(testHandle *testing.T) {
	pollCount := make(chan struct{}, 16)
	pendingServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		pollCount <- struct{}{}
		responseWriter.Header().Set("Content-Type", "application/json")
		_, _ = responseWriter.Write([]byte(`{"record_id":5,"uuid":"u","status":"processing","completed":false}`))
	}))
	defer pendingServer.Close()

	memory := NewMemory("test-key", WithURL(pendingServer.URL))
	callerContext, cancelCaller := context.WithCancel(context.Background())
	go func() {
		<-pollCount
		cancelCaller()
	}()
	_, waitError := memory.WaitForUpload(callerContext, 5, WaitUploadOptions{Interval: time.Hour, Timeout: 2 * time.Hour})
	assertCallerCancellation(testHandle, waitError)
}

// TestWaitForUploadWrapsCallerDeadline: the same select on ctx.Done(), but a
// deadline — a typed retryable timeout, never the raw context error.
func TestWaitForUploadWrapsCallerDeadline(testHandle *testing.T) {
	pendingServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		responseWriter.Header().Set("Content-Type", "application/json")
		_, _ = responseWriter.Write([]byte(`{"record_id":5,"uuid":"u","status":"processing","completed":false}`))
	}))
	defer pendingServer.Close()

	memory := NewMemory("test-key", WithURL(pendingServer.URL))
	deadlineContext, cancelDeadline := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelDeadline()
	_, waitError := memory.WaitForUpload(deadlineContext, 5, WaitUploadOptions{Interval: time.Hour, Timeout: 2 * time.Hour})
	var transportError *TransportError
	if !errors.As(waitError, &transportError) || transportError.Kind() != KindTimeout {
		testHandle.Fatalf("want a timeout *TransportError, got %T (%v)", waitError, waitError)
	}
	if !errors.Is(waitError, context.DeadlineExceeded) {
		testHandle.Error("errors.Is(err, context.DeadlineExceeded) must stay true")
	}
}

// TestNewTransportErrorClassification pins the classifier itself, including
// the http.Client.Timeout case (a net.Error with Timeout() true).
func TestNewTransportErrorClassification(testHandle *testing.T) {
	testCases := []struct {
		name          string
		cause         error
		wantKind      ErrorKind
		wantRetryable bool
	}{
		{"caller cancel", context.Canceled, KindTransport, false},
		{"deadline", context.DeadlineExceeded, KindTimeout, true},
		{"refused connection", errors.New("dial tcp: connection refused"), KindTransport, true},
	}
	for _, testCase := range testCases {
		classified := newTransportError("GET /api/v1/health", testCase.cause)
		if classified.Kind() != testCase.wantKind || classified.Retryable() != testCase.wantRetryable {
			testHandle.Errorf("%s: got %s / %v, want %s / %v", testCase.name,
				classified.Kind(), classified.Retryable(), testCase.wantKind, testCase.wantRetryable)
		}
	}
}
