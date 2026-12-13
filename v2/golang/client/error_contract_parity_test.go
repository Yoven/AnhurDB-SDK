package client

// error_contract_parity_test.go — one domain: the CROSS-SDK error contract
// fixture (v2/scripts/parity/error_cases.json) fed through the real Go
// response-to-error path. Python and TypeScript load the same file, so a case
// that passes here and fails there is a parity break, not a Go detail.
//
// Junior Tip [why a shared JSON file and not a Go table, 2026-12-13]: three
// hand-written tables drift — each SDK author "fixes" the expectation to match
// their own code. One fixture, read by all three, makes the expectation the
// single source of truth; an SDK can only pass by matching it.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// errorContractFixturePath is relative to this package directory, which is the
// working directory `go test` uses for package client.
var errorContractFixturePath = filepath.Join("..", "..", "scripts", "parity", "error_cases.json")

// errorContractCase is one row of the shared fixture.
type errorContractCase struct {
	Name    string            `json:"name"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`
	Expect  struct {
		Kind      string `json:"kind"`
		Retryable bool   `json:"retryable"`
		Status    int    `json:"status"`
		Code      string `json:"code"`
	} `json:"expect"`
}

// loadErrorContractCases reads and decodes the shared fixture, failing the
// test loudly when the file is missing or empty (an empty table would pass).
func loadErrorContractCases(testHandle *testing.T) []errorContractCase {
	testHandle.Helper()
	fixtureBytes, readError := os.ReadFile(errorContractFixturePath)
	if readError != nil {
		testHandle.Fatalf("reading the shared error fixture: %v", readError)
	}
	var fixture struct {
		Cases []errorContractCase `json:"cases"`
	}
	if decodeError := json.Unmarshal(fixtureBytes, &fixture); decodeError != nil {
		testHandle.Fatalf("decoding the shared error fixture: %v", decodeError)
	}
	if len(fixture.Cases) == 0 {
		testHandle.Fatal("the shared error fixture has no cases: the contract test would prove nothing")
	}
	return fixture.Cases
}

// contractFieldsOf extracts (kind, retryable, status, code) from an SDK error
// the way a caller would: the classification methods, then the status, then
// the machine code an *APIError carries.
func contractFieldsOf(classifiedError error) (ErrorKind, bool, int, string, bool) {
	var classified interface {
		Kind() ErrorKind
		Retryable() bool
	}
	if !errors.As(classifiedError, &classified) {
		return "", false, 0, "", false
	}
	status := 0
	var statusCarrier interface{ StatusCode() int }
	var apiError *APIError
	if errors.As(classifiedError, &statusCarrier) {
		status = statusCarrier.StatusCode()
	} else if errors.As(classifiedError, &apiError) {
		status = apiError.StatusCode
	}
	code := ""
	if errors.As(classifiedError, &apiError) {
		code = apiError.Code
	}
	return classified.Kind(), classified.Retryable(), status, code, true
}

// TestSharedErrorContractFixture is the cross-SDK parity contract test: every
// case of error_cases.json, served by a local fake server, read through the
// production HTTPConnection.Get → handleResponse path.
func TestSharedErrorContractFixture(testHandle *testing.T) {
	for _, contractCase := range loadErrorContractCases(testHandle) {
		contractCase := contractCase
		testHandle.Run(contractCase.Name, func(subTest *testing.T) {
			fakeServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
				for headerName, headerValue := range contractCase.Headers {
					responseWriter.Header().Set(headerName, headerValue)
				}
				responseWriter.Header().Set("Content-Type", "application/json")
				responseWriter.WriteHeader(contractCase.Status)
				_, _ = responseWriter.Write(contractCase.Body)
			}))
			defer fakeServer.Close()

			connection := NewConnection(fakeServer.URL, "test-key", 0)
			_, requestError := connection.Get(context.Background(), "/api/v1/records/7/content", nil)
			if requestError == nil {
				subTest.Fatalf("status %d produced no error", contractCase.Status)
			}
			if requestError.Error() == "" {
				subTest.Error("the error message must never be empty")
			}
			kind, retryable, status, code, classified := contractFieldsOf(requestError)
			if !classified {
				subTest.Fatalf("error %T (%v) exposes no Kind()/Retryable()", requestError, requestError)
			}
			if string(kind) != contractCase.Expect.Kind {
				subTest.Errorf("kind = %s, want %s", kind, contractCase.Expect.Kind)
			}
			if retryable != contractCase.Expect.Retryable {
				subTest.Errorf("retryable = %v, want %v", retryable, contractCase.Expect.Retryable)
			}
			if status != contractCase.Expect.Status {
				subTest.Errorf("status = %d, want %d", status, contractCase.Expect.Status)
			}
			if contractCase.Expect.Code != "" && code != contractCase.Expect.Code {
				subTest.Errorf("code = %q, want %q", code, contractCase.Expect.Code)
			}
		})
	}
}

// TestReadContentIntegrityFailureIsPermanent (F01) drives the public method a
// caller actually uses: ReadContent on a record whose stored bytes fail GCM
// verification. Retrying cannot help, so Retryable must be false, and the
// sentinel must match so callers can branch without reading the body.
func TestReadContentIntegrityFailureIsPermanent(testHandle *testing.T) {
	fakeServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		responseWriter.Header().Set("Content-Type", "application/json")
		responseWriter.WriteHeader(http.StatusInternalServerError)
		_, _ = responseWriter.Write([]byte(`{"error":"content_integrity","detail":"content failed integrity verification"}`))
	}))
	defer fakeServer.Close()

	memory := NewMemory("test-key", WithURL(fakeServer.URL))
	_, readError := memory.ReadContent(context.Background(), 7)
	if !errors.Is(readError, ErrContentIntegrity) {
		testHandle.Fatalf("errors.Is(err, ErrContentIntegrity) = false for %v", readError)
	}
	var apiError *APIError
	if !errors.As(readError, &apiError) {
		testHandle.Fatalf("want *APIError, got %T", readError)
	}
	if apiError.StatusCode != 500 || apiError.Kind() != KindServer || apiError.Retryable() || apiError.Code != ContentIntegrityCode {
		testHandle.Errorf("want 500/server/not retryable/content_integrity, got %d/%s/%v/%q",
			apiError.StatusCode, apiError.Kind(), apiError.Retryable(), apiError.Code)
	}
}

// TestPlainServerErrorIsNotContentIntegrity keeps the exception narrow: an
// ordinary 500 stays retryable and does not match the integrity sentinel.
func TestPlainServerErrorIsNotContentIntegrity(testHandle *testing.T) {
	fakeServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		responseWriter.WriteHeader(http.StatusInternalServerError)
		_, _ = responseWriter.Write([]byte(`{"error":"internal error"}`))
	}))
	defer fakeServer.Close()

	memory := NewMemory("test-key", WithURL(fakeServer.URL))
	_, readError := memory.ReadContent(context.Background(), 7)
	if errors.Is(readError, ErrContentIntegrity) {
		testHandle.Fatal("a plain 500 must not match ErrContentIntegrity")
	}
	var apiError *APIError
	if !errors.As(readError, &apiError) || !apiError.Retryable() || apiError.Code != "" {
		testHandle.Fatalf("a plain 500 must stay a retryable *APIError with no code, got %v", readError)
	}
}
