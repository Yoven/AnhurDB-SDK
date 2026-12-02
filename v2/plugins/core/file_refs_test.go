package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// file_refs_test.go — o lado de escrita dos file_refs: coleta dos caminhos editados,
// raiz do repositório, impressão digital e hash com limite.

// assistantToolLine builds one transcript line of an assistant message holding a
// single tool_use block with the given input object.
func assistantToolLine(testContext *testing.T, toolName string, toolInput map[string]interface{}) string {
	testContext.Helper()
	encodedLine, marshalError := json.Marshal(map[string]interface{}{
		"type": "assistant",
		"message": map[string]interface{}{
			"role": "assistant",
			"content": []map[string]interface{}{
				{"type": "tool_use", "name": toolName, "input": toolInput},
			},
		},
	})
	if marshalError != nil {
		testContext.Fatalf("encoding transcript line: %v", marshalError)
	}
	return string(encodedLine)
}

// hexSHA256Of returns the reference hash the tests compare against.
func hexSHA256Of(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// writeTestFile creates a file (and its parent directories) with the given content.
func writeTestFile(testContext *testing.T, filePath string, content string) {
	testContext.Helper()
	if mkdirError := os.MkdirAll(filepath.Dir(filePath), 0o755); mkdirError != nil {
		testContext.Fatalf("creating directory for %s: %v", filePath, mkdirError)
	}
	if writeError := os.WriteFile(filePath, []byte(content), 0o644); writeError != nil {
		testContext.Fatalf("writing %s: %v", filePath, writeError)
	}
}

func TestCollectEditedFilePaths(testContext *testing.T) {
	userLine, _ := json.Marshal(map[string]interface{}{
		"type": "user",
		"message": map[string]interface{}{"content": []map[string]interface{}{
			{"type": "tool_use", "name": "Edit", "input": map[string]interface{}{"file_path": "/abs/from/user.go"}},
		}},
	})
	stringContentLine, _ := json.Marshal(map[string]interface{}{
		"type": "assistant", "message": map[string]interface{}{"content": "just text"},
	})
	testCases := []struct {
		name  string
		lines []string
		want  []string
	}{
		{name: "the four edit tools are collected in order", want: []string{"/abs/a.go", "/abs/b.go", "/abs/c.go", "/abs/d.ipynb"},
			lines: []string{
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "/abs/a.go"}),
				assistantToolLine(testContext, "Write", map[string]interface{}{"file_path": "/abs/b.go"}),
				assistantToolLine(testContext, "MultiEdit", map[string]interface{}{"file_path": "/abs/c.go"}),
				assistantToolLine(testContext, "NotebookEdit", map[string]interface{}{"notebook_path": "/abs/d.ipynb"}),
			}},
		{name: "read-only and shell tools are ignored", want: nil,
			lines: []string{
				assistantToolLine(testContext, "Read", map[string]interface{}{"file_path": "/abs/a.go"}),
				assistantToolLine(testContext, "Bash", map[string]interface{}{"command": "rm /abs/a.go"}),
				assistantToolLine(testContext, "Grep", map[string]interface{}{"path": "/abs"}),
			}},
		{name: "user lines are ignored even when they look like an edit", want: nil, lines: []string{string(userLine)}},
		{name: "a relative path has no anchor and is ignored", want: []string{"/abs/kept.go"},
			lines: []string{
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "relative/x.go"}),
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "/abs/kept.go"}),
			}},
		{name: "duplicates collapse in first-seen order and paths are cleaned", want: []string{"/abs/x.go", "/abs/y.go"},
			lines: []string{
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "/abs/x.go"}),
				assistantToolLine(testContext, "Write", map[string]interface{}{"file_path": "/abs/y.go"}),
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "/abs/sub/../x.go"}),
			}},
		{name: "unparseable, empty and string-content lines are skipped", want: []string{"/abs/ok.go"},
			lines: []string{
				"{not json", "", string(stringContentLine),
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "/abs/ok.go"}),
			}},
		{name: "a wrong-typed input is skipped, not fatal", want: []string{"/abs/ok.go"},
			lines: []string{
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": 42}),
				assistantToolLine(testContext, "Edit", map[string]interface{}{"file_path": "/abs/ok.go"}),
			}},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			got := collectEditedFilePaths(testCase.lines)
			if !reflect.DeepEqual(got, testCase.want) {
				subTest.Errorf("paths = %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestFindRepositoryRoot(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	gitDirectoryRepo := filepath.Join(workspace, "dirrepo")
	gitFileRepo := filepath.Join(workspace, "filerepo")
	writeTestFile(testContext, filepath.Join(gitDirectoryRepo, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(gitDirectoryRepo, "pkg", "deep", "a.go"), "package a")
	writeTestFile(testContext, filepath.Join(gitFileRepo, ".git"), "gitdir: /elsewhere")
	writeTestFile(testContext, filepath.Join(gitFileRepo, "b.go"), "package b")

	if got := findRepositoryRoot(filepath.Join(gitDirectoryRepo, "pkg", "deep", "a.go")); got != gitDirectoryRepo {
		testContext.Errorf(".git directory: root = %q, want %q", got, gitDirectoryRepo)
	}
	if got := findRepositoryRoot(filepath.Join(gitFileRepo, "b.go")); got != gitFileRepo {
		testContext.Errorf(".git file (worktree): root = %q, want %q", got, gitFileRepo)
	}
	loneFile := filepath.Join(workspace, "lone", "c.go")
	writeTestFile(testContext, loneFile, "package c")
	if got := findRepositoryRoot(loneFile); got != "" && !strings.HasPrefix(workspace, got) {
		// An ancestor of the temp dir may legitimately hold a .git on a dev machine;
		// what must never happen is a root BELOW the workspace for a file with no repo.
		testContext.Errorf("no repository: root = %q, want \"\" or an ancestor of the workspace", got)
	}
}

// resolvedTempDir returns a temp dir with symlinks resolved so path comparisons are exact.
func resolvedTempDir(testContext *testing.T) string {
	testContext.Helper()
	resolved, resolveError := filepath.EvalSymlinks(testContext.TempDir())
	if resolveError != nil {
		testContext.Fatalf("resolving temp dir: %v", resolveError)
	}
	return resolved
}

func TestFingerprintEditedFiles(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	repository := filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, ".git", "HEAD"), "ref")
	repoFile := filepath.Join(repository, "internal", "x.go")
	writeTestFile(testContext, repoFile, "package x // v1")
	missingFile := filepath.Join(repository, "gone.go")
	directoryPath := filepath.Join(repository, "internal")

	refs, skippedCount := fingerprintEditedFiles([]string{repoFile, missingFile, directoryPath})
	if skippedCount != 2 {
		testContext.Errorf("skipped = %d, want 2 (missing file + directory)", skippedCount)
	}
	want := []fileRef{{Root: repository, Path: "internal/x.go", SHA256: hexSHA256Of("package x // v1")}}
	if !reflect.DeepEqual(refs, want) {
		testContext.Errorf("refs = %+v, want %+v", refs, want)
	}
}

// A file with no repository above it anchors to its own directory. The temp dir sits
// under /tmp, which has no .git, but a developer machine may — so the assertion is on
// the ref actually produced for a root-less case built from findRepositoryRoot's contract.
func TestFingerprintWithoutRepositoryUsesTheFileDirectory(testContext *testing.T) {
	loneFile := filepath.Join(resolvedTempDir(testContext), "solo", "notes.md")
	writeTestFile(testContext, loneFile, "hello")
	if findRepositoryRoot(loneFile) != "" {
		testContext.Skip("an ancestor of the temp dir is a git repository on this machine")
	}
	refs, skippedCount := fingerprintEditedFiles([]string{loneFile})
	if skippedCount != 0 || len(refs) != 1 {
		testContext.Fatalf("refs=%v skipped=%d", refs, skippedCount)
	}
	if refs[0].Root != filepath.Dir(loneFile) || refs[0].Path != "notes.md" || refs[0].SHA256 != hexSHA256Of("hello") {
		testContext.Errorf("ref = %+v", refs[0])
	}
}

func TestFingerprintCapsAtMaxFileRefsPerDelta(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	var filePaths []string
	for fileNumber := 0; fileNumber < maxFileRefsPerDelta+7; fileNumber++ {
		filePath := filepath.Join(workspace, "f"+strconv.Itoa(fileNumber)+".txt")
		writeTestFile(testContext, filePath, "content "+strconv.Itoa(fileNumber))
		filePaths = append(filePaths, filePath)
	}
	refs, skippedCount := fingerprintEditedFiles(filePaths)
	if len(refs) != maxFileRefsPerDelta || skippedCount != 7 {
		testContext.Errorf("refs=%d skipped=%d, want %d and 7", len(refs), skippedCount, maxFileRefsPerDelta)
	}
}

func TestHashFileSHA256(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	regularFile := filepath.Join(workspace, "regular.txt")
	writeTestFile(testContext, regularFile, "twelve bytes")
	bigFile := filepath.Join(workspace, "big.bin")
	writeTestFile(testContext, bigFile, strings.Repeat("x", 100))

	if got, hashError := hashFileSHA256(regularFile); hashError != nil || got != hexSHA256Of("twelve bytes") {
		testContext.Errorf("regular file: hash=%q error=%v", got, hashError)
	}
	if _, hashError := hashFileSHA256(workspace); hashError == nil {
		testContext.Error("a directory must be refused")
	}
	if _, hashError := hashFileSHA256WithLimit(bigFile, 99); hashError == nil {
		testContext.Error("a file over the cap must be refused")
	}
	if got, hashError := hashFileSHA256WithLimit(bigFile, 100); hashError != nil || got != hexSHA256Of(strings.Repeat("x", 100)) {
		testContext.Errorf("a file exactly at the cap must be hashed: hash=%q error=%v", got, hashError)
	}
	if _, hashError := hashFileSHA256("/dev/zero"); hashError == nil {
		testContext.Error("a device file must be refused, never read")
	}
	if _, hashError := hashFileSHA256(filepath.Join(workspace, "missing")); hashError == nil {
		testContext.Error("a missing file must be an error")
	}
}
