// transcript_lines_test.go — proves readLines survives oversized transcript lines
// and keeps the exact line split (and line count) the persist cursor depends on.
package core

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeTranscriptFixture writes content to a temp file and returns its path.
func writeTranscriptFixture(testContext *testing.T, content string) string {
	testContext.Helper()
	fixturePath := filepath.Join(testContext.TempDir(), "transcript.jsonl")
	if writeError := os.WriteFile(fixturePath, []byte(content), 0o600); writeError != nil {
		testContext.Fatal(writeError)
	}
	return fixturePath
}

func TestReadLinesWithLimitSplitsLikeScanLines(testContext *testing.T) {
	testCases := []struct {
		name          string
		content       string
		expectedLines []string
	}{
		{"empty file", "", nil},
		{"trailing newline adds no empty line", "a\nb\n", []string{"a", "b"}},
		{"last line without newline is kept", "a\nb", []string{"a", "b"}},
		{"crlf is stripped", "a\r\nb\r\n", []string{"a", "b"}},
		{"blank lines are kept", "a\n\nb\n", []string{"a", "", "b"}},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			lines, oversized, readError := readLinesWithLimit(writeTranscriptFixture(subTest, testCase.content), 64)
			if readError != nil {
				subTest.Fatal(readError)
			}
			if len(oversized) != 0 {
				subTest.Fatalf("unexpected oversized lines: %+v", oversized)
			}
			if !reflect.DeepEqual(lines, testCase.expectedLines) {
				subTest.Fatalf("lines = %q, want %q", lines, testCase.expectedLines)
			}
		})
	}
}

// TestReadLinesWithLimitSkipsOversizedLineKeepingCount is the 2026-12-02 regression:
// one line above the cap used to fail the whole read ("bufio.Scanner: token too
// long"), freezing the session's persist forever.
func TestReadLinesWithLimitSkipsOversizedLineKeepingCount(testContext *testing.T) {
	const lineLimit = 64
	hugeLine := strings.Repeat("x", 5*lineLimit)
	content := `{"type":"user"}` + "\n" + hugeLine + "\n" + `{"type":"assistant"}` + "\n"

	lines, oversized, readError := readLinesWithLimit(writeTranscriptFixture(testContext, content), lineLimit)
	if readError != nil {
		testContext.Fatalf("oversized line must not fail the read: %v", readError)
	}
	expectedLines := []string{`{"type":"user"}`, "", `{"type":"assistant"}`}
	if !reflect.DeepEqual(lines, expectedLines) {
		testContext.Fatalf("lines = %q, want %q (placeholder must keep the count)", lines, expectedLines)
	}
	expectedOversized := []oversizedLine{{lineNumber: 2, byteCount: len(hugeLine) + 1}}
	if !reflect.DeepEqual(oversized, expectedOversized) {
		testContext.Fatalf("oversized = %+v, want %+v", oversized, expectedOversized)
	}
}

// TestReadLinesWithLimitLineLargerThanReaderBuffer crosses the bufio.Reader's own
// 1 MiB buffer, the path where ReadSlice returns ErrBufferFull mid-line.
func TestReadLinesWithLimitLineLargerThanReaderBuffer(testContext *testing.T) {
	bigLine := strings.Repeat("y", 3*1024*1024)
	content := "first\n" + bigLine + "\nlast"

	lines, oversized, readError := readLinesWithLimit(writeTranscriptFixture(testContext, content), 4*1024*1024)
	if readError != nil {
		testContext.Fatal(readError)
	}
	if len(oversized) != 0 || len(lines) != 3 || lines[1] != bigLine || lines[2] != "last" {
		testContext.Fatalf("got %d lines, oversized=%+v; big line intact=%v", len(lines), oversized, len(lines) > 1 && lines[1] == bigLine)
	}

	lines, oversized, readError = readLinesWithLimit(writeTranscriptFixture(testContext, content), 2*1024*1024)
	if readError != nil {
		testContext.Fatal(readError)
	}
	if len(lines) != 3 || lines[1] != "" || len(oversized) != 1 || oversized[0].byteCount != len(bigLine)+1 {
		testContext.Fatalf("over the cap: lines=%d oversized=%+v", len(lines), oversized)
	}
}

func TestReadLinesMissingFileReturnsError(testContext *testing.T) {
	if _, _, readError := readLines(filepath.Join(testContext.TempDir(), "absent.jsonl")); readError == nil {
		testContext.Fatal("missing file must return an error (reconcile relies on it)")
	}
}
