package client

// client_key_export_test.go — wire shape, local validation, error mapping,
// secret hygiene, status decoding and WaitForExport against the fake.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestExportCreate_PackageBodyShape(t *testing.T) {
	fake := newFakeExportServer(t)
	jobID, createError := newTestExportAPI(fake).CreateExport(context.Background(), ExportRequest{
		Scope: ExportScopeClient, Recipients: []string{"age1abc", "age1def"},
	})
	if createError != nil || jobID != "job-1" {
		t.Fatalf("CreateExport = %q, %v", jobID, createError)
	}
	sent := fake.recorded()[0]
	if sent.method != http.MethodPost || sent.path != "/api/v1/client/export" || sent.apiKey != "client_key_secret" || sent.hasTenantHeader {
		t.Errorf("wrong request: %s %s key=%q tenantHeader=%v", sent.method, sent.path, sent.apiKey, sent.hasTenantHeader)
	}
	want := map[string]interface{}{"scope": "client", "recipients": []interface{}{"age1abc", "age1def"}}
	if !reflect.DeepEqual(sent.body, want) {
		t.Errorf("body = %v, want %v (no format, no edge_key)", sent.body, want)
	}
}

func TestExportCreate_PlaintextTenantBodyShape(t *testing.T) {
	fake := newFakeExportServer(t)
	_, createError := newTestExportAPI(fake).CreateExport(context.Background(), ExportRequest{
		Scope: ExportScopeTenant, TenantID: "geral", Plaintext: true, Format: ExportFormatPackage,
	})
	if createError != nil {
		t.Fatal(createError)
	}
	want := map[string]interface{}{"scope": "tenant", "tenant_id": "geral", "plaintext": true}
	if got := fake.recorded()[0].body; !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
}

func TestExportCreate_EdgeBodyShape(t *testing.T) {
	fake := newFakeExportServer(t)
	_, createError := newTestExportAPI(fake).CreateExport(context.Background(), ExportRequest{
		Scope: ExportScopeTenant, TenantID: "geral", EdgeKey: exportTestKey,
	})
	if createError != nil {
		t.Fatal(createError)
	}
	want := map[string]interface{}{"scope": "tenant", "tenant_id": "geral", "format": "edge", "edge_key": exportTestKey}
	if got := fake.recorded()[0].body; !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, want %v", got, want)
	}
}

func TestExportCreate_LocalValidationSendsNothing(t *testing.T) {
	fake := newFakeExportServer(t)
	api := newTestExportAPI(fake)
	cases := map[string]ExportRequest{
		"edge key too short":       {Scope: ExportScopeClient, EdgeKey: strings.Repeat("k", 15)},
		"edge key too long":        {Scope: ExportScopeClient, EdgeKey: strings.Repeat("k", 257)},
		"edge with recipients":     {Scope: ExportScopeClient, EdgeKey: exportTestKey, Recipients: []string{"age1abc"}},
		"edge with plaintext":      {Scope: ExportScopeClient, EdgeKey: exportTestKey, Plaintext: true},
		"edge format without key":  {Scope: ExportScopeClient, Format: ExportFormatEdge},
		"package format with key":  {Scope: ExportScopeClient, Format: ExportFormatPackage, EdgeKey: exportTestKey},
		"tenant scope no tenant":   {Scope: ExportScopeTenant, EdgeKey: exportTestKey},
		"client scope with tenant": {Scope: ExportScopeClient, TenantID: "geral", Plaintext: true},
		"unknown scope":            {Scope: "everything", Plaintext: true},
		"unknown format":           {Scope: ExportScopeClient, Format: "zip", Plaintext: true},
	}
	for caseName, request := range cases {
		_, createError := api.CreateExport(context.Background(), request)
		var apiError *APIError
		if !errors.As(createError, &apiError) || apiError.StatusCode != 400 || apiError.Kind() != KindInvalidRequest || apiError.Retryable() {
			t.Errorf("%s: want a local 400 invalid_request, got %v", caseName, createError)
			continue
		}
		if request.EdgeKey != "" && strings.Contains(createError.Error(), request.EdgeKey) {
			t.Errorf("%s: error text contains the edge key: %v", caseName, createError)
		}
	}
	if count := len(fake.recorded()); count != 0 {
		t.Errorf("local refusals sent %d requests, want 0", count)
	}
	// Boundaries are accepted: 16 and 256 bytes.
	for _, length := range []int{16, 256} {
		if _, createError := api.CreateExport(context.Background(), ExportRequest{Scope: ExportScopeClient, EdgeKey: strings.Repeat("k", length)}); createError != nil {
			t.Errorf("edge key of %d bytes refused: %v", length, createError)
		}
	}
}

func TestExportCreate_ErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		retryAfter string
		wantCode   string
		wantKind   ErrorKind
		wantRetry  time.Duration
		wantSent   error
	}{
		{"active job", 409, `{"error":"export_in_progress","detail":"x"}`, "", "export_in_progress", KindConflict, 0, nil},
		{"expired", 410, `{"error":"export_expired"}`, "", "export_expired", KindInvalidRequest, 0, nil},
		{"busy", 503, `{"error":"export_busy","detail":"max 2"}`, "60", "export_busy", KindUnavailable, 60 * time.Second, ErrServerError},
		{"disk", 507, `{"error":"insufficient_storage"}`, "", "insufficient_storage", KindServer, 0, ErrServerError},
		{"scope", 403, `{"error":"admin_scope_required"}`, "", "admin_scope_required", KindAuth, 0, ErrUnauthorized},
		{"tenant", 404, `{"error":"tenant_not_found"}`, "", "tenant_not_found", KindNotFound, 0, ErrNotFound},
		{"bad key", 400, `{"error":"invalid_edge_key"}`, "", "invalid_edge_key", KindInvalidRequest, 0, ErrInvalidQuery},
		{"junk retry-after", 503, `{"error":"export_busy"}`, "Fri, 01 Jan 2027 00:00:00 GMT", "export_busy", KindUnavailable, 0, ErrServerError},
	}
	for _, testCase := range cases {
		fake := newFakeExportServer(t)
		fake.createStatus, fake.createBody, fake.createRetryAfter = testCase.status, testCase.body, testCase.retryAfter
		_, createError := newTestExportAPI(fake).CreateExport(context.Background(), ExportRequest{Scope: ExportScopeClient, Plaintext: true})
		var apiError *ClientAPIError
		if !errors.As(createError, &apiError) {
			t.Fatalf("%s: want *ClientAPIError, got %T %v", testCase.name, createError, createError)
		}
		if apiError.Status != testCase.status || apiError.Code != testCase.wantCode || apiError.Kind() != testCase.wantKind || apiError.RetryAfter != testCase.wantRetry {
			t.Errorf("%s: got status=%d code=%q kind=%s retryAfter=%s", testCase.name, apiError.Status, apiError.Code, apiError.Kind(), apiError.RetryAfter)
		}
		if testCase.wantSent != nil && !errors.Is(createError, testCase.wantSent) {
			t.Errorf("%s: errors.Is(%v) is false", testCase.name, testCase.wantSent)
		}
	}
}

func TestExportCreate_EdgeKeyNeverInErrorsOrFormatting(t *testing.T) {
	fake := newFakeExportServer(t)
	// A hostile or buggy server that echoes the request back.
	fake.createStatus = 400
	fake.createBody = fmt.Sprintf(`{"error":"invalid_edge_key","detail":"bad %s"}`, exportTestKey)
	request := ExportRequest{Scope: ExportScopeClient, EdgeKey: exportTestKey}
	_, createError := newTestExportAPI(fake).CreateExport(context.Background(), request)
	if createError == nil || strings.Contains(createError.Error(), exportTestKey) {
		t.Fatalf("error leaks the key: %v", createError)
	}
	var apiError *ClientAPIError
	errors.As(createError, &apiError)
	if strings.Contains(fmt.Sprintf("%+v %#v", apiError, apiError), exportTestKey) {
		t.Errorf("error struct formatting leaks the key")
	}
	// Non-JSON echo goes through Body.
	fake.createBody = "oops " + exportTestKey
	_, createError = newTestExportAPI(fake).CreateExport(context.Background(), request)
	if createError == nil || strings.Contains(createError.Error(), exportTestKey) {
		t.Fatalf("raw-body error leaks the key: %v", createError)
	}
	for _, rendered := range []string{
		fmt.Sprintf("%v", request), fmt.Sprintf("%+v", request), fmt.Sprintf("%#v", request),
		fmt.Sprintf("%s", &request),
	} {
		if strings.Contains(rendered, exportTestKey) {
			t.Errorf("formatting leaks the key: %v", rendered)
		}
	}
	var logOutput stringSink
	slog.New(slog.NewTextHandler(&logOutput, nil)).Info("export", "request", request)
	if strings.Contains(logOutput.text.String(), exportTestKey) || !strings.Contains(logOutput.text.String(), "redacted") {
		t.Errorf("slog output = %q", logOutput.text.String())
	}
}

// stringSink is an io.Writer collecting log output.
type stringSink struct{ text strings.Builder }

func (sink *stringSink) Write(chunk []byte) (int, error) { return sink.text.Write(chunk) }

func TestExportStatus_DecodesEveryField(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.statusSequence = []map[string]interface{}{succeededStatus(1234)}
	status, statusError := newTestExportAPI(fake).ExportStatus(context.Background(), "job-1")
	if statusError != nil {
		t.Fatal(statusError)
	}
	if fake.recorded()[0].path != "/api/v1/client/export/job-1" {
		t.Errorf("path = %s", fake.recorded()[0].path)
	}
	if status.JobID != "job-1" || status.Status != ExportStatusSucceeded || status.SizeBytes != 1234 || status.ManifestSHA256 != "ab12" ||
		status.Format != "package" || status.Scope != "client" || status.Plaintext || !status.IsTerminal() ||
		!status.ExpiresAt.Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)) || status.DownloadURL == "" {
		t.Errorf("decoded = %+v", status)
	}
}

func TestExportStatus_FailedCarriesErrorAndBadAnswersAreRefused(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.statusSequence = []map[string]interface{}{{"job_id": "job-1", "status": "failed", "error": "disk full"}}
	status, statusError := newTestExportAPI(fake).ExportStatus(context.Background(), "job-1")
	if statusError != nil || status.Error != "disk full" || !status.IsTerminal() || !status.ExpiresAt.IsZero() {
		t.Errorf("failed status = %+v, %v", status, statusError)
	}
	fake.statusSequence = []map[string]interface{}{{"job_id": "job-1"}}
	if _, badError := newTestExportAPI(fake).ExportStatus(context.Background(), "job-1"); !errors.Is(badError, ErrUnexpectedResponse) {
		t.Errorf("missing status: want unexpected_response, got %v", badError)
	}
	fake.statusSequence = []map[string]interface{}{{"job_id": "job-1", "status": "running", "expires_at": "yesterday"}}
	if _, badError := newTestExportAPI(fake).ExportStatus(context.Background(), "job-1"); !errors.Is(badError, ErrUnexpectedResponse) {
		t.Errorf("bad timestamp: want unexpected_response, got %v", badError)
	}
	if _, emptyError := newTestExportAPI(fake).ExportStatus(context.Background(), " "); emptyError == nil {
		t.Error("empty job id accepted")
	}
}

func TestExportWait_PollsUntilTerminal(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.statusSequence = []map[string]interface{}{
		{"job_id": "job-1", "status": "queued"}, {"job_id": "job-1", "status": "running"}, succeededStatus(10),
	}
	status, waitError := newTestExportAPI(fake).WaitForExport(context.Background(), "job-1", WaitExportOptions{Interval: time.Millisecond, Timeout: 5 * time.Second})
	if waitError != nil || status.Status != ExportStatusSucceeded || len(fake.recorded()) != 3 {
		t.Errorf("wait = %+v, %v after %d polls", status, waitError, len(fake.recorded()))
	}
}

func TestExportWait_FailedIsReturnedTimeoutIsAnError(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.statusSequence = []map[string]interface{}{{"job_id": "job-1", "status": "failed", "error": "boom"}}
	status, waitError := newTestExportAPI(fake).WaitForExport(context.Background(), "job-1", WaitExportOptions{Interval: time.Millisecond})
	if waitError != nil || status.Status != ExportStatusFailed || status.Error != "boom" {
		t.Errorf("failed job: %+v, %v", status, waitError)
	}
	fake.statusSequence = []map[string]interface{}{{"job_id": "job-1", "status": "running"}}
	started := time.Now()
	_, waitError = newTestExportAPI(fake).WaitForExport(context.Background(), "job-1", WaitExportOptions{Interval: time.Hour, Timeout: 50 * time.Millisecond})
	if !errors.Is(waitError, ErrExportWaitTimeout) || time.Since(started) > 5*time.Second {
		t.Errorf("want ErrExportWaitTimeout quickly (interval clamped to the deadline), got %v after %s", waitError, time.Since(started))
	}
}
