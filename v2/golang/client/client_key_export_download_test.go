package client

// client_key_export_download_test.go — streaming, Range resume and refusals of
// DownloadExport against the fake.

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// exportTestBytes is a deterministic, incompressible 3 MiB package stand-in.
func exportTestBytes() []byte {
	packageBytes := make([]byte, 3<<20)
	rand.New(rand.NewSource(7)).Read(packageBytes)
	return packageBytes
}

func readFileOrFail(t *testing.T, path string) []byte {
	t.Helper()
	content, readError := os.ReadFile(path)
	if readError != nil {
		t.Fatalf("reading %s: %v", path, readError)
	}
	return content
}

func TestExportDownload_StreamsToDiskWithoutPartialLeftover(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.downloadBytes = exportTestBytes()
	destination := filepath.Join(t.TempDir(), "out.anhur")
	download, downloadError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", destination)
	if downloadError != nil {
		t.Fatal(downloadError)
	}
	if !bytes.Equal(readFileOrFail(t, destination), fake.downloadBytes) || download.Bytes != int64(len(fake.downloadBytes)) || download.ResumedFrom != 0 {
		t.Errorf("content or result wrong: %+v", download)
	}
	if _, statError := os.Stat(destination + ".partial"); !os.IsNotExist(statError) {
		t.Errorf("partial file left behind: %v", statError)
	}
	sent := fake.recorded()[0]
	if sent.method != http.MethodGet || sent.path != "/api/v1/client/export/job-1/download" || sent.apiKey != "client_key_secret" || fake.rangeHeaders[0] != "" {
		t.Errorf("request = %+v range=%q", sent, fake.rangeHeaders[0])
	}
}

func TestExportDownload_ResumesFromPartialWithRange(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.downloadBytes = exportTestBytes()
	destination := filepath.Join(t.TempDir(), "out.anhur")
	const alreadyOnDisk = 1<<20 + 17
	if writeError := os.WriteFile(destination+".partial", fake.downloadBytes[:alreadyOnDisk], 0o600); writeError != nil {
		t.Fatal(writeError)
	}
	download, downloadError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", destination)
	if downloadError != nil {
		t.Fatal(downloadError)
	}
	if fake.rangeHeaders[0] != "bytes=1048593-" {
		t.Errorf("Range = %q, want bytes=1048593-", fake.rangeHeaders[0])
	}
	if !bytes.Equal(readFileOrFail(t, destination), fake.downloadBytes) || download.ResumedFrom != alreadyOnDisk {
		t.Errorf("resumed content wrong or ResumedFrom=%d", download.ResumedFrom)
	}
}

func TestExportDownload_InterruptedThenResumed(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.downloadBytes = exportTestBytes()
	fake.downloadMode = "abort-after:1000000"
	destination := filepath.Join(t.TempDir(), "out.anhur")
	api := newTestExportAPI(fake)
	_, firstError := api.DownloadExport(context.Background(), "job-1", destination)
	if firstError == nil {
		t.Fatal("a cut connection must be an error")
	}
	var transportError *TransportError
	if !errors.As(firstError, &transportError) {
		t.Errorf("want *TransportError, got %T", firstError)
	}
	partialSize := partialFileSize(destination + ".partial")
	if partialSize == 0 || partialSize >= int64(len(fake.downloadBytes)) {
		t.Fatalf("partial size = %d, want a resume point", partialSize)
	}
	if _, statError := os.Stat(destination); !os.IsNotExist(statError) {
		t.Error("destination must not exist before the download completes")
	}
	if _, secondError := api.DownloadExport(context.Background(), "job-1", destination); secondError != nil {
		t.Fatal(secondError)
	}
	if !bytes.Equal(readFileOrFail(t, destination), fake.downloadBytes) {
		t.Error("resumed file differs from the package")
	}
	if want := "bytes=" + strconv.FormatInt(partialSize, 10) + "-"; fake.rangeHeaders[1] != want {
		t.Errorf("second Range = %q, want %q", fake.rangeHeaders[1], want)
	}
}

func TestExportDownload_ServerIgnoringRangeRestartsFromZero(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.downloadBytes = exportTestBytes()
	fake.downloadMode = "ignore-range"
	destination := filepath.Join(t.TempDir(), "out.anhur")
	if writeError := os.WriteFile(destination+".partial", []byte("stale-garbage"), 0o600); writeError != nil {
		t.Fatal(writeError)
	}
	download, downloadError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", destination)
	if downloadError != nil || download.ResumedFrom != 0 || !bytes.Equal(readFileOrFail(t, destination), fake.downloadBytes) {
		t.Errorf("200 to a Range request must overwrite the partial file: %+v %v", download, downloadError)
	}
}

func TestExportDownload_416WhenPartialIsCompleteOrStale(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.downloadBytes = exportTestBytes()
	directory := t.TempDir()
	complete := filepath.Join(directory, "complete.anhur")
	if writeError := os.WriteFile(complete+".partial", fake.downloadBytes, 0o600); writeError != nil {
		t.Fatal(writeError)
	}
	if _, downloadError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", complete); downloadError != nil ||
		!bytes.Equal(readFileOrFail(t, complete), fake.downloadBytes) {
		t.Errorf("complete partial must be promoted: %v", downloadError)
	}
	stale := filepath.Join(directory, "stale.anhur")
	oversized := append(append([]byte(nil), fake.downloadBytes...), 1, 2, 3)
	if writeError := os.WriteFile(stale+".partial", oversized, 0o600); writeError != nil {
		t.Fatal(writeError)
	}
	if _, downloadError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", stale); downloadError != nil ||
		!bytes.Equal(readFileOrFail(t, stale), fake.downloadBytes) {
		t.Errorf("oversized partial must be discarded and refetched: %v", downloadError)
	}
}

func TestExportDownload_RefusalsCreateNoFile(t *testing.T) {
	fake := newFakeExportServer(t)
	fake.downloadError = "job is running"
	destination := filepath.Join(t.TempDir(), "out.anhur")
	_, downloadError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", destination)
	var apiError *ClientAPIError
	if !errors.As(downloadError, &apiError) || apiError.Status != 409 || apiError.Code != "export_not_ready" {
		t.Fatalf("want 409 export_not_ready, got %v", downloadError)
	}
	for _, leftover := range []string{destination, destination + ".partial"} {
		if _, statError := os.Stat(leftover); !os.IsNotExist(statError) {
			t.Errorf("%s must not exist after a refusal", leftover)
		}
	}
	if _, emptyError := newTestExportAPI(fake).DownloadExport(context.Background(), "job-1", ""); emptyError == nil {
		t.Error("empty destination accepted")
	}
}
