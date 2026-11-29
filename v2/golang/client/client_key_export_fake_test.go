package client

// client_key_export_fake_test.go — an in-process fake of the export routes.
// Shapes follow AnhurDB docs/API_CLIENT_EXPORT.md and server/handler/client_export*.go:
//
//	POST /api/v1/client/export                   202 {"job_id"} or {"error","detail"}
//	GET  /api/v1/client/export/{job_id}          status JSON
//	GET  /api/v1/client/export/{job_id}/download bytes, Range via http.ServeContent

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const exportTestKey = "sealed-edge-key-0123456789"

// fakeExportServer records requests and answers from configurable fields.
type fakeExportServer struct {
	server *httptest.Server
	mutex  sync.Mutex
	// requests are the recorded requests (body already read).
	requests []recordedClientRequest
	// rangeHeaders is the Range header of each download request ("" = none).
	rangeHeaders []string
	// createStatus/createBody override the POST answer when createStatus != 0.
	createStatus     int
	createBody       string
	createRetryAfter string
	// statusSequence is served one per GET status call; the last repeats.
	statusSequence []map[string]interface{}
	statusCalls    int
	// downloadBytes is the package; downloadMode selects how it is served.
	downloadBytes []byte
	downloadMode  string // "" = ServeContent, "ignore-range" = always 200, "abort-after:<n>" = cut the first request
	downloadCalls int
	downloadError string // when set, answers 409 export_not_ready
}

func newFakeExportServer(t *testing.T) *fakeExportServer {
	t.Helper()
	fake := &fakeExportServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/client/export", fake.create)
	mux.HandleFunc("GET /api/v1/client/export/{job_id}", fake.status)
	mux.HandleFunc("GET /api/v1/client/export/{job_id}/download", fake.download)
	fake.server = httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		rawBody, _ := io.ReadAll(httpRequest.Body)
		decoded := map[string]interface{}{}
		_ = json.Unmarshal(rawBody, &decoded)
		_, hasTenantHeader := httpRequest.Header["X-Tenant-Id"]
		fake.mutex.Lock()
		fake.requests = append(fake.requests, recordedClientRequest{
			method: httpRequest.Method, path: httpRequest.URL.Path, apiKey: httpRequest.Header.Get("X-API-Key"),
			hasTenantHeader: hasTenantHeader, body: decoded, rawBody: string(rawBody),
		})
		fake.rangeHeaders = append(fake.rangeHeaders, httpRequest.Header.Get("Range"))
		fake.mutex.Unlock()
		mux.ServeHTTP(responseWriter, httpRequest)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (fake *fakeExportServer) recorded() []recordedClientRequest {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return append([]recordedClientRequest(nil), fake.requests...)
}

func (fake *fakeExportServer) create(responseWriter http.ResponseWriter, _ *http.Request) {
	if fake.createStatus != 0 {
		if fake.createRetryAfter != "" {
			responseWriter.Header().Set("Retry-After", fake.createRetryAfter)
		}
		responseWriter.Header().Set("Content-Type", "application/json")
		responseWriter.WriteHeader(fake.createStatus)
		_, _ = io.WriteString(responseWriter, fake.createBody)
		return
	}
	writeJSONBody(responseWriter, 202, map[string]string{"job_id": "job-1", "status": "queued", "status_url": "/api/v1/client/export/job-1"})
}

func (fake *fakeExportServer) status(responseWriter http.ResponseWriter, _ *http.Request) {
	fake.mutex.Lock()
	index := fake.statusCalls
	if index >= len(fake.statusSequence) {
		index = len(fake.statusSequence) - 1
	}
	fake.statusCalls++
	answer := fake.statusSequence[index]
	fake.mutex.Unlock()
	writeJSONBody(responseWriter, 200, answer)
}

func (fake *fakeExportServer) download(responseWriter http.ResponseWriter, httpRequest *http.Request) {
	fake.mutex.Lock()
	fake.downloadCalls++
	call := fake.downloadCalls
	fake.mutex.Unlock()
	if fake.downloadError != "" {
		writeJSONBody(responseWriter, 409, map[string]string{"error": "export_not_ready", "detail": fake.downloadError})
		return
	}
	responseWriter.Header().Set("Content-Type", "application/octet-stream")
	switch {
	case fake.downloadMode == "ignore-range":
		responseWriter.Header().Set("Content-Length", strconv.Itoa(len(fake.downloadBytes)))
		_, _ = responseWriter.Write(fake.downloadBytes)
	case strings.HasPrefix(fake.downloadMode, "abort-after:") && call == 1:
		cutAt, _ := strconv.Atoi(strings.TrimPrefix(fake.downloadMode, "abort-after:"))
		responseWriter.Header().Set("Content-Length", strconv.Itoa(len(fake.downloadBytes)))
		_, _ = responseWriter.Write(fake.downloadBytes[:cutAt])
		responseWriter.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // closes the connection mid-body
	default:
		http.ServeContent(responseWriter, httpRequest, "export.bin", time.Time{}, bytes.NewReader(fake.downloadBytes))
	}
}

// newTestExportAPI points a ClientAPI at the fake.
func newTestExportAPI(fake *fakeExportServer) *ClientAPI {
	return NewClientAPI("client_key_secret", WithURL(fake.server.URL))
}

// succeededStatus is a finished job's status body.
func succeededStatus(sizeBytes int) map[string]interface{} {
	return map[string]interface{}{
		"job_id": "job-1", "status": "succeeded", "scope": "client", "format": "package", "plaintext": false,
		"created_at": "2026-11-29T10:00:00Z", "size_bytes": sizeBytes, "manifest_sha256": "ab12",
		"expires_at": "2026-12-02T10:00:00Z", "download_url": "/api/v1/client/export/job-1/download",
	}
}
