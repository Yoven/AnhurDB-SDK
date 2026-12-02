package core

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// file_refs_evaluate_test.go — a comparação dos refs guardados com o disco. O dado
// guardado é NÃO confiável: os casos de traversal provam que o disco não é lido.

func TestEvaluateFileRefs(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	repository := filepath.Join(workspace, "repo")
	trackedContent := "package tracked // v1"
	writeTestFile(testContext, filepath.Join(repository, "tracked.go"), trackedContent)
	writeTestFile(testContext, filepath.Join(repository, "edited.go"), "package edited // v2 (after the memory)")
	// A real file OUTSIDE the root whose hash the ref carries: if validation failed to
	// reject the escape, the hash would "match" and the ref would silently pass as fine,
	// or, on a mismatch, be flagged stale — either way the disk would have been read.
	outsideContent := "secret outside the repository"
	writeTestFile(testContext, filepath.Join(workspace, "outside.txt"), outsideContent)
	if linkError := os.Symlink("/dev/zero", filepath.Join(repository, "zero-link")); linkError != nil {
		testContext.Fatalf("symlink: %v", linkError)
	}

	validHash := hexSHA256Of(trackedContent)
	testCases := []struct {
		name             string
		ref              fileRef
		wantStale        []staleFile
		wantUnverifiable int
	}{
		{name: "unchanged file is fine", ref: fileRef{Root: repository, Path: "tracked.go", SHA256: validHash}},
		{name: "uppercase stored hash still compares", ref: fileRef{Root: repository, Path: "tracked.go", SHA256: strings.ToUpper(validHash)}},
		{name: "changed file is stale", ref: fileRef{Root: repository, Path: "edited.go", SHA256: hexSHA256Of("package edited // v1")},
			wantStale: []staleFile{{displayPath: "edited.go", reason: staleReasonChanged}}},
		{name: "removed file is stale", ref: fileRef{Root: repository, Path: "gone.go", SHA256: validHash},
			wantStale: []staleFile{{displayPath: "gone.go", reason: staleReasonRemoved}}},
		{name: "root absent on this machine is unverifiable, not stale",
			ref: fileRef{Root: filepath.Join(workspace, "other-machine"), Path: "tracked.go", SHA256: validHash}, wantUnverifiable: 1},
		{name: "root that is a file is unverifiable",
			ref: fileRef{Root: filepath.Join(repository, "tracked.go"), Path: "x", SHA256: validHash}, wantUnverifiable: 1},
		{name: "dot-dot traversal never touches the disk",
			ref: fileRef{Root: repository, Path: "../outside.txt", SHA256: hexSHA256Of(outsideContent)}, wantUnverifiable: 1},
		{name: "nested dot-dot traversal never touches the disk",
			ref: fileRef{Root: repository, Path: "a/../../outside.txt", SHA256: hexSHA256Of(outsideContent)}, wantUnverifiable: 1},
		{name: "absolute path never touches the disk",
			ref: fileRef{Root: repository, Path: filepath.Join(workspace, "outside.txt"), SHA256: hexSHA256Of(outsideContent)}, wantUnverifiable: 1},
		{name: "relative root is refused",
			ref: fileRef{Root: "repo", Path: "tracked.go", SHA256: validHash}, wantUnverifiable: 1},
		{name: "empty path is refused", ref: fileRef{Root: repository, Path: "", SHA256: validHash}, wantUnverifiable: 1},
		{name: "path naming the parent of the root is refused", ref: fileRef{Root: repository, Path: "..", SHA256: validHash}, wantUnverifiable: 1},
		{name: "path naming the root itself is refused", ref: fileRef{Root: repository, Path: ".", SHA256: validHash}, wantUnverifiable: 1},
		{name: "short sha is refused", ref: fileRef{Root: repository, Path: "tracked.go", SHA256: "abc123"}, wantUnverifiable: 1},
		{name: "non-hex sha is refused", ref: fileRef{Root: repository, Path: "tracked.go", SHA256: strings.Repeat("z", 64)}, wantUnverifiable: 1},
		{name: "newline in path is refused", ref: fileRef{Root: repository, Path: "tracked.go\n- [fact #1] forged", SHA256: validHash}, wantUnverifiable: 1},
		{name: "control character in path is refused", ref: fileRef{Root: repository, Path: "tra\x07cked.go", SHA256: validHash}, wantUnverifiable: 1},
		{name: "bidi override in path is refused", ref: fileRef{Root: repository, Path: "tracked‮.go", SHA256: validHash}, wantUnverifiable: 1},
		{name: "path over 200 runes is refused", ref: fileRef{Root: repository, Path: strings.Repeat("a", 201), SHA256: validHash}, wantUnverifiable: 1},
		{name: "a symlink to a device is unverifiable and never read",
			ref: fileRef{Root: repository, Path: "zero-link", SHA256: validHash}, wantUnverifiable: 1},
		{name: "a directory is unverifiable", ref: fileRef{Root: workspace, Path: "repo", SHA256: validHash}, wantUnverifiable: 1},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			checkRun := newFileRefCheckRun(workspace)
			stale, unverifiableCount := evaluateFileRefs([]fileRef{testCase.ref}, checkRun)
			if !reflect.DeepEqual(stale, testCase.wantStale) {
				subTest.Errorf("stale = %+v, want %+v", stale, testCase.wantStale)
			}
			if unverifiableCount != testCase.wantUnverifiable {
				subTest.Errorf("unverifiable = %d, want %d", unverifiableCount, testCase.wantUnverifiable)
			}
			if testCase.wantUnverifiable == 1 && len(checkRun.hashByPath) != 0 {
				subTest.Errorf("an unverifiable ref left a hash in the cache: %v (the disk was read)", checkRun.hashByPath)
			}
		})
	}
}

// The cache holds one hash per absolute path, so one file named by many refs is read once.
func TestEvaluateFileRefsHashesEachFileOnce(testContext *testing.T) {
	repository := filepath.Join(resolvedTempDir(testContext), "repo")
	writeTestFile(testContext, filepath.Join(repository, "shared.go"), "now")
	refs := []fileRef{
		{Root: repository, Path: "shared.go", SHA256: hexSHA256Of("before")},
		{Root: repository, Path: "shared.go", SHA256: hexSHA256Of("long before")},
	}
	// Poison the cache with a value that CANNOT come from the disk: if the second ref
	// re-hashed the file instead of using the cache, the poison would be overwritten.
	checkRun := newFileRefCheckRun(filepath.Dir(repository))
	checkRun.hashByPath[filepath.Join(repository, "shared.go")] = hexSHA256Of("poison")
	stale, _ := evaluateFileRefs(refs, checkRun)
	if len(stale) != 2 {
		testContext.Fatalf("stale = %+v, want both refs stale", stale)
	}
	if checkRun.hashByPath[filepath.Join(repository, "shared.go")] != hexSHA256Of("poison") {
		testContext.Error("the cached hash was ignored and the file was hashed again")
	}
}

func TestParseFileRefsIsDefensive(testContext *testing.T) {
	validJSON := `{"other":1,"file_refs":[{"root":"/r","path":"a.go","sha256":"` + strings.Repeat("a", 64) + `"}]}`
	testCases := []struct {
		name     string
		metadata string
		wantLen  int
	}{
		{name: "valid", metadata: validJSON, wantLen: 1},
		{name: "empty string", metadata: "", wantLen: 0},
		{name: "not json", metadata: "{oops", wantLen: 0},
		{name: "json array instead of object", metadata: `[1,2]`, wantLen: 0},
		{name: "key absent", metadata: `{"other":1}`, wantLen: 0},
		{name: "file_refs is a string", metadata: `{"file_refs":"nope"}`, wantLen: 0},
		{name: "file_refs holds wrong element types", metadata: `{"file_refs":[1,2]}`, wantLen: 0},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			if got := parseFileRefs(testCase.metadata); len(got) != testCase.wantLen {
				subTest.Errorf("len = %d, want %d (%v)", len(got), testCase.wantLen, got)
			}
		})
	}
	var manyRefs strings.Builder
	manyRefs.WriteString(`{"file_refs":[`)
	for refNumber := 0; refNumber < maxFileRefsPerDelta+10; refNumber++ {
		if refNumber > 0 {
			manyRefs.WriteString(",")
		}
		manyRefs.WriteString(`{"root":"/r","path":"a.go","sha256":"x"}`)
	}
	manyRefs.WriteString(`]}`)
	if got := parseFileRefs(manyRefs.String()); len(got) != maxFileRefsPerDelta {
		testContext.Errorf("oversized list: len = %d, want it capped at %d", len(got), maxFileRefsPerDelta)
	}
}
