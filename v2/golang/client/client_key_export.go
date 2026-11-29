package client

// client_key_export.go — CreateExport, ExportStatus and WaitForExport on
// ClientAPI (/api/v1/client/export, scope admin on a CLIENT key). The download
// lives in client_key_export_download.go. Parity: Python client_key_export.py,
// TypeScript clientKeyExport.ts.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const exportPath = "/api/v1/client/export"

// ErrExportWaitTimeout is returned by WaitForExport when the job did not reach
// a terminal status within the timeout. Use errors.Is.
var ErrExportWaitTimeout = errors.New("export wait timed out")

// WaitExportOptions configures WaitForExport; zero values take the defaults.
type WaitExportOptions struct {
	// Interval is the pause between polls (default 5s).
	Interval time.Duration
	// Timeout is the total wait budget (default 30m).
	Timeout time.Duration
}

const (
	exportWaitDefaultInterval = 5 * time.Second
	exportWaitDefaultTimeout  = 30 * time.Minute
)

// CreateExport starts an export job and returns its job id (HTTP 202).
//
// Refusals are *ClientAPIError with Code: 400 recipient_required /
// invalid_recipient / invalid_edge_key / edge_key_exclusive, 403
// admin_scope_required, 404 tenant_not_found, 409 export_in_progress, 503
// export_busy (RetryAfter is the server's Retry-After), 507
// insufficient_storage.
//
// Junior Tip [no retry, and why a 409 is not an error to swallow]: starting a
// job is not idempotent. A 409 means this client already has an active job;
// retrying would not create a second one, it would just be refused again. The
// SDK reports it and the caller decides whether to poll the active job.
func (api *ClientAPI) CreateExport(ctx context.Context, request ExportRequest) (string, error) {
	if validationError := request.validate(); validationError != nil {
		return "", validationError
	}
	responseBody, sendError := api.send(ctx, "POST", exportPath, request.wireBody())
	if sendError != nil {
		return "", redactExportError(sendError, request.EdgeKey)
	}
	var answer struct {
		JobID string `json:"job_id"`
	}
	if decodeError := decodeObject("POST", exportPath, responseBody, &answer); decodeError != nil {
		return "", decodeError
	}
	if answer.JobID == "" {
		return "", unexpectedClientResponse("POST", exportPath, missingField("job_id"))
	}
	return answer.JobID, nil
}

// redactExportError removes the edge key from every text field of a server
// refusal, in case a proxy or server echoes the request.
//
// Junior Tip [defence in depth]: AnhurDB never echoes edge_key today. The
// guarantee "the key is in no error text" must not depend on that staying true.
func redactExportError(sendError error, edgeKey string) error {
	var apiError *ClientAPIError
	if edgeKey == "" || !errors.As(sendError, &apiError) {
		return sendError
	}
	apiError.Code = strings.ReplaceAll(apiError.Code, edgeKey, "[redacted]")
	apiError.Detail = strings.ReplaceAll(apiError.Detail, edgeKey, "[redacted]")
	apiError.Body = strings.ReplaceAll(apiError.Body, edgeKey, "[redacted]")
	return apiError
}

// requireExportJobID refuses an empty job id and escapes the rest for the path.
func requireExportJobID(jobID string) (string, error) {
	if strings.TrimSpace(jobID) == "" {
		return "", newValidationError("INVALID_PARAM: client API: job_id is required")
	}
	return url.PathEscape(jobID), nil
}

// ExportStatus reads one job. 404 job_not_found covers an unknown id AND a job
// of another client; 410 export_expired is the owner after the 72 hours.
func (api *ClientAPI) ExportStatus(ctx context.Context, jobID string) (*ExportJobStatus, error) {
	escapedJobID, idError := requireExportJobID(jobID)
	if idError != nil {
		return nil, idError
	}
	path := exportPath + "/" + escapedJobID
	responseBody, sendError := api.send(ctx, "GET", path, nil)
	if sendError != nil {
		return nil, sendError
	}
	var answer struct {
		JobID          string `json:"job_id"`
		Status         string `json:"status"`
		Scope          string `json:"scope"`
		Format         string `json:"format"`
		Plaintext      bool   `json:"plaintext"`
		CreatedAt      string `json:"created_at"`
		SizeBytes      int64  `json:"size_bytes"`
		ManifestSHA256 string `json:"manifest_sha256"`
		ExpiresAt      string `json:"expires_at"`
		DownloadURL    string `json:"download_url"`
		Error          string `json:"error"`
	}
	if decodeError := decodeObject("GET", path, responseBody, &answer); decodeError != nil {
		return nil, decodeError
	}
	if answer.JobID == "" || answer.Status == "" {
		return nil, unexpectedClientResponse("GET", path, missingField("status"))
	}
	createdAt, createdError := parseExportTime(answer.CreatedAt)
	expiresAt, expiresError := parseExportTime(answer.ExpiresAt)
	if createdError != nil || expiresError != nil {
		return nil, unexpectedClientResponse("GET", path, "a timestamp is not RFC 3339")
	}
	return &ExportJobStatus{
		JobID: answer.JobID, Status: answer.Status, Scope: answer.Scope, Format: answer.Format,
		Plaintext: answer.Plaintext, CreatedAt: createdAt, SizeBytes: answer.SizeBytes,
		ManifestSHA256: answer.ManifestSHA256, ExpiresAt: expiresAt, DownloadURL: answer.DownloadURL,
		Error: answer.Error,
	}, nil
}

// parseExportTime reads an optional RFC 3339 timestamp ("" is the zero time).
func parseExportTime(text string) (time.Time, error) {
	if text == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, text)
}

// WaitForExport polls ExportStatus until the job is terminal and returns that
// status. A "failed" or "expired" job is RETURNED, not an error: its Error text
// is data the caller must read. Only a transport/server refusal or
// ErrExportWaitTimeout is an error.
//
// Junior Tip [why the loop re-checks the clock before sleeping]: sleeping a full
// Interval past the deadline would overshoot Timeout by up to Interval. The wait
// is clamped to the time left, so the timeout is honest.
func (api *ClientAPI) WaitForExport(ctx context.Context, jobID string, options WaitExportOptions) (*ExportJobStatus, error) {
	if options.Interval <= 0 {
		options.Interval = exportWaitDefaultInterval
	}
	if options.Timeout <= 0 {
		options.Timeout = exportWaitDefaultTimeout
	}
	deadline := time.Now().Add(options.Timeout)
	for {
		status, statusError := api.ExportStatus(ctx, jobID)
		if statusError != nil {
			return nil, statusError
		}
		if status.IsTerminal() {
			return status, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("%w: job %s still %s after %s", ErrExportWaitTimeout, jobID, status.Status, options.Timeout)
		}
		pause := options.Interval
		if pause > remaining {
			pause = remaining
		}
		select {
		case <-ctx.Done():
			return nil, newTransportError("GET "+exportPath, ctx.Err())
		case <-time.After(pause):
		}
	}
}
