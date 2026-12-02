// transcript_lines.go — reads a Claude Code JSONL transcript (or its archive copy)
// into lines, surviving lines of any size.
//
// Why this file exists: until 2026-12-02 readLines used bufio.Scanner with a 16 MiB
// cap. One transcript line above the cap (a huge tool output) made the WHOLE read
// fail with "bufio.Scanner: token too long", persist returned without advancing the
// cursor, and every later persist of that session hit the same line again — the
// session silently stopped being saved for good. Here an oversized line is replaced
// by an empty placeholder and reported, so the rest of the session keeps flowing.
package core

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
)

// maxTranscriptLineBytes is the largest transcript line kept in memory. Larger lines
// are skipped (see oversizedLine). 16 MiB is the cap the old Scanner already had, so
// no line that was readable before is dropped now.
const maxTranscriptLineBytes = 16 * 1024 * 1024

// oversizedLine describes one transcript line that was too large to keep.
type oversizedLine struct {
	lineNumber int // 1-based, same numbering as the "persist: lines A-B" log
	byteCount  int // full size of the line on disk, newline included
}

// readLines returns every line of the file at path, with the trailing "\n" (and a
// "\r" before it) removed — the same split bufio.ScanLines produced.
func readLines(path string) ([]string, []oversizedLine, error) {
	return readLinesWithLimit(path, maxTranscriptLineBytes)
}

// readLinesWithLimit is readLines with an explicit cap, so tests can exercise the
// oversized path without writing 16 MiB fixtures.
//
// Junior Tip [the placeholder keeps the cursor honest]: an oversized line is NOT
// removed from the slice — it becomes "". The persist cursor is a LINE COUNT into
// this slice; dropping the entry would shift every later index by one and the next
// persist would skip (or repeat) a real line. "" is not valid JSON, so
// extractConversation already ignores it like any other non-dialogue line.
//
// Junior Tip [why not a bigger Scanner buffer]: any fixed Scanner cap fails the
// whole read on the first line above it. Raising the cap only moves the cliff;
// reading fragment by fragment and discarding the excess bounds memory without
// ever failing on size.
func readLinesWithLimit(path string, lineLimitBytes int) ([]string, []oversizedLine, error) {
	transcriptFile, openError := os.Open(path)
	if openError != nil {
		return nil, nil, openError
	}
	defer transcriptFile.Close()

	lineReader := bufio.NewReaderSize(transcriptFile, 1024*1024)
	var lines []string
	var oversized []oversizedLine
	var currentLine []byte
	currentLineBytes := 0
	currentLineTooLong := false

	for {
		fragment, readError := lineReader.ReadSlice('\n')
		currentLineBytes += len(fragment)
		if !currentLineTooLong {
			if len(currentLine)+len(fragment) > lineLimitBytes {
				// Stop buffering: the rest of this line is only counted, never kept.
				currentLineTooLong = true
				currentLine = nil
			} else {
				currentLine = append(currentLine, fragment...)
			}
		}
		if errors.Is(readError, bufio.ErrBufferFull) {
			continue // same line continues in the next fragment
		}
		reachedEnd := errors.Is(readError, io.EOF)
		if readError != nil && !reachedEnd {
			return nil, nil, readError
		}
		if reachedEnd && currentLineBytes == 0 {
			break // file ended right after a newline: no extra empty line
		}

		if currentLineTooLong {
			oversized = append(oversized, oversizedLine{lineNumber: len(lines) + 1, byteCount: currentLineBytes})
			lines = append(lines, "")
		} else {
			trimmedLine := bytes.TrimSuffix(currentLine, []byte("\n"))
			trimmedLine = bytes.TrimSuffix(trimmedLine, []byte("\r"))
			lines = append(lines, string(trimmedLine))
		}
		currentLine = currentLine[:0]
		currentLineBytes = 0
		currentLineTooLong = false
		if reachedEnd {
			break // last line had no trailing newline (e.g. mid-write)
		}
	}
	return lines, oversized, nil
}
