package client

// client_key_export_download.go — DownloadExport: stream a finished export to
// disk without holding it in memory, resuming a partial file with HTTP Range.
// Parity: Python client_key_export_download.py, TypeScript
// clientKeyExportDownload.ts.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
)

// partialSuffix is appended to the destination while a download is unfinished.
const partialSuffix = ".partial"

// ExportDownload describes a finished download.
type ExportDownload struct {
	// Path is the final file (the partial file was renamed to it).
	Path string
	// Bytes is the size of the finished file.
	Bytes int64
	// ResumedFrom is the offset the transfer continued from (0 = fresh start).
	ResumedFrom int64
}

// DownloadExport streams GET /api/v1/client/export/{job_id}/download into
// destinationPath. Bytes go to destinationPath+".partial" and the file is
// renamed only when the size matches what the server announced, so a reader of
// destinationPath never sees a truncated package.
//
// Resume: if the partial file exists the request carries Range: bytes=N- and,
// on 206, the transfer appends. If the server answers 200 (it ignored Range)
// the partial file is truncated and rewritten; if it answers 416 the partial
// file is either already complete (N equals the total) or discarded and the
// download restarts once from zero. After an interrupted transfer simply call
// DownloadExport again with the same arguments.
//
// Junior Tip [why the http.Client timeout is lifted here]: http.Client.Timeout
// covers the WHOLE exchange including reading the body, so the 30 s default
// would cut any package that takes longer than that to download. The copy below
// removes that wall-clock limit and leaves cancellation to ctx; pass a context
// with a deadline (or cancel it) to bound the transfer. Redirects stay blocked,
// so X-API-Key never follows a 3xx.
//
// Junior Tip [the package is not verified here]: manifest_sha256 is the hash of
// MANIFEST.json INSIDE the package, not of the downloaded bytes. Compare it
// after decrypting and unpacking, against the value from ExportStatus.
func (api *ClientAPI) DownloadExport(ctx context.Context, jobID, destinationPath string) (*ExportDownload, error) {
	escapedJobID, idError := requireExportJobID(jobID)
	if idError != nil {
		return nil, idError
	}
	if strings.TrimSpace(destinationPath) == "" {
		return nil, newValidationError("INVALID_PARAM: client API: destination path is required")
	}
	if api == nil || api.conn == nil || api.conn.APIKey == "" {
		return nil, ErrEmptyAPIKey
	}
	path := exportPath + "/" + escapedJobID + "/download"
	partialPath := destinationPath + partialSuffix
	for attempt := 0; attempt < 2; attempt++ {
		offset := partialFileSize(partialPath)
		download, restart, attemptError := api.downloadAttempt(ctx, path, partialPath, offset)
		if attemptError != nil {
			return nil, attemptError
		}
		if restart {
			if removeError := os.Remove(partialPath); removeError != nil && !os.IsNotExist(removeError) {
				return nil, fmt.Errorf("discarding stale partial export: %w", removeError)
			}
			continue
		}
		if renameError := os.Rename(partialPath, destinationPath); renameError != nil {
			return nil, fmt.Errorf("finishing export download: %w", renameError)
		}
		download.Path = destinationPath
		return download, nil
	}
	return nil, unexpectedClientResponse("GET", path, "server kept answering 416 for a fresh download")
}

// partialFileSize is the size of the partial file, 0 when it does not exist.
func partialFileSize(partialPath string) int64 {
	info, statError := os.Stat(partialPath)
	if statError != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// downloadAttempt performs ONE GET. restart=true means "the partial file is
// useless, delete it and ask again from zero".
func (api *ClientAPI) downloadAttempt(ctx context.Context, path, partialPath string, offset int64) (*ExportDownload, bool, error) {
	httpRequest, requestError := api.conn.newRequest(ctx, http.MethodGet, api.conn.BaseURL+path, nil)
	if requestError != nil {
		return nil, false, wrapRequestError("creating GET request", requestError)
	}
	api.conn.setAuthHeaders(httpRequest)
	// identity: a transparently decompressed body would break the byte offsets
	// that Range and the size check rely on.
	httpRequest.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		httpRequest.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	streamingClient := *api.conn.HTTPClient
	streamingClient.Timeout = 0
	httpResponse, doError := streamingClient.Do(httpRequest)
	if doError != nil {
		return nil, false, newTransportError("GET "+path, doError)
	}
	defer httpResponse.Body.Close()

	switch httpResponse.StatusCode {
	case http.StatusOK:
		return api.writeBody(path, partialPath, httpResponse, 0, httpResponse.ContentLength)
	case http.StatusPartialContent:
		rangeStart, total, parsed := parseContentRange(httpResponse.Header.Get("Content-Range"))
		if !parsed || rangeStart != offset || offset == 0 {
			return nil, false, unexpectedClientResponse("GET", path, "206 answer does not continue the requested offset")
		}
		return api.writeBody(path, partialPath, httpResponse, offset, total)
	case http.StatusRequestedRangeNotSatisfiable:
		_, total, _ := parseContentRange(httpResponse.Header.Get("Content-Range"))
		if offset > 0 && total == offset {
			return &ExportDownload{Bytes: offset, ResumedFrom: offset}, false, nil
		}
		if offset > 0 {
			return nil, true, nil
		}
	}
	responseBody, _ := io.ReadAll(io.LimitReader(httpResponse.Body, 64*1024))
	refusal := clientAPIErrorFromBody(httpResponse.StatusCode, http.MethodGet, path, responseBody)
	refusal.RetryAfter = parseRetryAfter(httpResponse.Header.Get("Retry-After"))
	return nil, false, refusal
}

// writeBody copies the body to the partial file (appending when offset > 0)
// and checks the final size against expectedTotal (-1 = unknown).
func (api *ClientAPI) writeBody(path, partialPath string, httpResponse *http.Response, offset, expectedTotal int64) (*ExportDownload, bool, error) {
	openFlags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if offset > 0 {
		openFlags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	partialFile, openError := os.OpenFile(partialPath, openFlags, 0o600)
	if openError != nil {
		return nil, false, fmt.Errorf("opening export destination: %w", openError)
	}
	copied, copyError := io.Copy(partialFile, httpResponse.Body)
	syncError := partialFile.Sync()
	closeError := partialFile.Close()
	if copyError != nil {
		// The partial file stays on disk on purpose: it is the resume point.
		return nil, false, newTransportError("GET "+path, copyError)
	}
	if syncError != nil || closeError != nil {
		return nil, false, fmt.Errorf("flushing export destination: %w", firstError(syncError, closeError))
	}
	finalSize := offset + copied
	if expectedTotal >= 0 && finalSize != expectedTotal {
		return nil, false, unexpectedClientResponse("GET", path,
			fmt.Sprintf("download ended at %d of %d bytes; call DownloadExport again to resume", finalSize, expectedTotal))
	}
	return &ExportDownload{Bytes: finalSize, ResumedFrom: offset}, false, nil
}

// firstError returns the first non-nil error.
func firstError(candidates ...error) error {
	for _, candidate := range candidates {
		if candidate != nil {
			return candidate
		}
	}
	return nil
}

// parseContentRange reads "bytes START-END/TOTAL" and "bytes */TOTAL". start is
// -1 for the "*" form; total is -1 when the server wrote "*" or nothing.
func parseContentRange(headerValue string) (start, total int64, parsed bool) {
	rangeText, found := strings.CutPrefix(strings.TrimSpace(headerValue), "bytes ")
	if !found {
		return -1, -1, false
	}
	span, totalText, found := strings.Cut(rangeText, "/")
	if !found {
		return -1, -1, false
	}
	total = -1
	if totalText != "*" {
		parsedTotal, totalError := strconv.ParseInt(totalText, 10, 64)
		if totalError != nil {
			return -1, -1, false
		}
		total = parsedTotal
	}
	if span == "*" {
		return -1, total, true
	}
	startText, _, found := strings.Cut(span, "-")
	parsedStart, startError := strconv.ParseInt(startText, 10, 64)
	if !found || startError != nil {
		return -1, -1, false
	}
	return parsedStart, total, true
}
