package core

import (
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"
)

// file_refs_path_walk_test.go — a stored path is inspected component by component and a
// symlink below the root is never followed. Security review of 2026-12-03: os.Stat on the
// whole path followed a project symlink out of the root, and "removed" versus silence
// told the writer of the ref whether a file OUTSIDE the project existed.

// symlinkedRepository builds workspace/repo with a real directory, a symlink that leaves
// the root (escape -> ../outside), one that stays inside it (inner -> real) and a file
// that is itself a symlink; workspace/outside holds one file.
func symlinkedRepository(testContext *testing.T) (workspace string, repository string) {
	testContext.Helper()
	workspace = resolvedTempDir(testContext)
	repository = filepath.Join(workspace, "repo")
	writeTestFile(testContext, filepath.Join(repository, "real", "file.txt"), "inside")
	writeTestFile(testContext, filepath.Join(workspace, "outside", "present.txt"), "outside")
	for linkName, linkTarget := range map[string]string{
		"escape":        filepath.Join(workspace, "outside"),
		"inner":         filepath.Join(repository, "real"),
		"file-link.txt": filepath.Join(repository, "real", "file.txt"),
	} {
		if linkError := os.Symlink(linkTarget, filepath.Join(repository, linkName)); linkError != nil {
			testContext.Fatalf("symlink %s: %v", linkName, linkError)
		}
	}
	return workspace, repository
}

// The property that closes the oracle: through a symlink that leaves the root, a file
// that EXISTS and a file that does NOT exist get the same answer.
func TestExistenceOutsideTheRootIsNeverRevealedThroughASymlink(testContext *testing.T) {
	workspace, repository := symlinkedRepository(testContext)
	answerFor := func(relativePath string, content string) ([]staleFile, int) {
		return evaluateFileRefs([]fileRef{{Root: repository, Path: relativePath, SHA256: hexSHA256Of(content)}},
			newFileRefCheckRun(workspace))
	}

	presentStale, presentUnverifiable := answerFor("escape/present.txt", "a guess that is wrong")
	absentStale, absentUnverifiable := answerFor("escape/absent.txt", "a guess that is wrong")
	matchingStale, matchingUnverifiable := answerFor("escape/present.txt", "outside")

	if len(absentStale) != 0 || absentUnverifiable != 1 {
		testContext.Errorf("a file missing OUTSIDE the root answered stale=%+v unverifiable=%d, want silence (unverifiable)",
			absentStale, absentUnverifiable)
	}
	if !reflect.DeepEqual(presentStale, absentStale) || presentUnverifiable != absentUnverifiable {
		testContext.Errorf("existing and missing files outside the root answer differently: %+v/%d vs %+v/%d",
			presentStale, presentUnverifiable, absentStale, absentUnverifiable)
	}
	if !reflect.DeepEqual(matchingStale, absentStale) || matchingUnverifiable != absentUnverifiable {
		testContext.Errorf("a correct hash guess for a file outside the root answers differently: %+v/%d",
			matchingStale, matchingUnverifiable)
	}
}

func TestStoredPathWalk(testContext *testing.T) {
	workspace, repository := symlinkedRepository(testContext)
	testCases := []struct {
		name             string
		path             string
		content          string
		wantStale        []staleFile
		wantUnverifiable int
	}{
		{name: "a real file that matches", path: "real/file.txt", content: "inside"},
		{name: "a real file that differs", path: "real/file.txt", content: "older",
			wantStale: []staleFile{{displayPath: "real/file.txt", reason: staleReasonChanged}}},
		{name: "a file gone from a real directory is removed", path: "real/gone.txt", content: "x",
			wantStale: []staleFile{{displayPath: "real/gone.txt", reason: staleReasonRemoved}}},
		{name: "a file in a directory that is gone is removed", path: "gone-dir/gone.txt", content: "x",
			wantStale: []staleFile{{displayPath: "gone-dir/gone.txt", reason: staleReasonRemoved}}},
		{name: "through a symlink that stays inside the root: unverifiable (the documented price)",
			path: "inner/file.txt", content: "inside", wantUnverifiable: 1},
		{name: "a file that is itself a symlink: unverifiable", path: "file-link.txt", content: "inside", wantUnverifiable: 1},
		{name: "a component that is a regular file: unverifiable", path: "real/file.txt/child", content: "x", wantUnverifiable: 1},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			stale, unverifiableCount := evaluateFileRefs(
				[]fileRef{{Root: repository, Path: testCase.path, SHA256: hexSHA256Of(testCase.content)}},
				newFileRefCheckRun(workspace))
			if !reflect.DeepEqual(stale, testCase.wantStale) {
				subTest.Errorf("stale = %+v, want %+v", stale, testCase.wantStale)
			}
			if unverifiableCount != testCase.wantUnverifiable {
				subTest.Errorf("unverifiable = %d, want %d", unverifiableCount, testCase.wantUnverifiable)
			}
		})
	}
}

// inspectedRealFile returns the path and walked info of repo/real/file.txt.
func inspectedRealFile(testContext *testing.T, repository string) (string, os.FileInfo) {
	testContext.Helper()
	inspectedPath := filepath.Join(repository, "real", "file.txt")
	pathState, inspectedInfo := inspectStoredPath(repository, inspectedPath)
	if pathState != storedPathPresent {
		testContext.Fatalf("setup: walk state = %d, want present", pathState)
	}
	return inspectedPath, inspectedInfo
}

func TestHashInspectedFileHashesTheFileTheWalkSaw(testContext *testing.T) {
	_, repository := symlinkedRepository(testContext)
	inspectedPath, inspectedInfo := inspectedRealFile(testContext, repository)

	contentHash, hashError := hashInspectedFile(inspectedPath, inspectedInfo, maxFileRefHashBytes)

	if hashError != nil || contentHash != hexSHA256Of("inside") {
		testContext.Errorf("hash = %q err = %v, want the hash of the inspected file", contentHash, hashError)
	}
}

// Security review of 2026-12-03: between the walk and the open, a component can be
// swapped for a symlink. The hash must then be refused, not taken from the new target.
func TestHashInspectedFileRefusesAPathSwappedAfterTheWalk(testContext *testing.T) {
	testContext.Run("the file itself became a symlink to a file outside the root", func(subTest *testing.T) {
		workspace, repository := symlinkedRepository(subTest)
		inspectedPath, inspectedInfo := inspectedRealFile(subTest, repository)
		if removeError := os.Remove(inspectedPath); removeError != nil {
			subTest.Fatal(removeError)
		}
		if linkError := os.Symlink(filepath.Join(workspace, "outside", "present.txt"), inspectedPath); linkError != nil {
			subTest.Fatal(linkError)
		}
		if contentHash, hashError := hashInspectedFile(inspectedPath, inspectedInfo, maxFileRefHashBytes); hashError == nil {
			subTest.Errorf("hashed %q through a symlink that appeared after the walk", contentHash)
		}
	})
	testContext.Run("a directory on the way became a symlink to a directory outside the root", func(subTest *testing.T) {
		workspace, repository := symlinkedRepository(subTest)
		inspectedPath, inspectedInfo := inspectedRealFile(subTest, repository)
		writeTestFile(subTest, filepath.Join(workspace, "outside", "file.txt"), "outside twin")
		if renameError := os.Rename(filepath.Join(repository, "real"), filepath.Join(repository, "real-moved")); renameError != nil {
			subTest.Fatal(renameError)
		}
		if linkError := os.Symlink(filepath.Join(workspace, "outside"), filepath.Join(repository, "real")); linkError != nil {
			subTest.Fatal(linkError)
		}
		contentHash, hashError := hashInspectedFile(inspectedPath, inspectedInfo, maxFileRefHashBytes)
		if hashError == nil {
			subTest.Errorf("hashed %q from a directory swapped after the walk (outside twin = %q)",
				contentHash, hexSHA256Of("outside twin"))
		}
	})
	testContext.Run("the name now points at a FIFO: refused at once, never blocks", func(subTest *testing.T) {
		_, repository := symlinkedRepository(subTest)
		inspectedPath, inspectedInfo := inspectedRealFile(subTest, repository)
		if removeError := os.Remove(inspectedPath); removeError != nil {
			subTest.Fatal(removeError)
		}
		if fifoError := syscall.Mkfifo(inspectedPath, 0o600); fifoError != nil {
			subTest.Skipf("cannot create a FIFO here: %v", fifoError)
		}
		finished := make(chan error, 1)
		go func() {
			_, hashError := hashInspectedFile(inspectedPath, inspectedInfo, maxFileRefHashBytes)
			finished <- hashError
		}()
		select {
		case hashError := <-finished:
			if hashError == nil {
				subTest.Error("a FIFO was hashed")
			}
		case <-time.After(5 * time.Second):
			subTest.Error("opening a FIFO blocked: the hook would hang")
		}
	})
}

// The evaluation must hash the handle the walk inspected. A file swapped for a symlink in
// the gap between the two — here by a hasher that does the swap and then calls the real
// one — must come out unverifiable, even though the outside file has the EXPECTED hash.
func TestEvaluationRefusesAFileSwappedBetweenTheWalkAndTheHash(testContext *testing.T) {
	workspace, repository := symlinkedRepository(testContext)
	swappedPath := filepath.Join(repository, "real", "file.txt")
	checkRun := newFileRefCheckRun(workspace)
	swapRan := false
	checkRun.hashOverride = func(filePath string, inspectedInfo os.FileInfo, maxBytes int64) (string, error) {
		swapRan = true
		if removeError := os.Remove(swappedPath); removeError != nil {
			testContext.Fatal(removeError)
		}
		if linkError := os.Symlink(filepath.Join(workspace, "outside", "present.txt"), swappedPath); linkError != nil {
			testContext.Fatal(linkError)
		}
		return hashInspectedFile(filePath, inspectedInfo, maxBytes)
	}

	stale, unverifiableCount := evaluateFileRefs(
		[]fileRef{{Root: repository, Path: "real/file.txt", SHA256: hexSHA256Of("outside")}}, checkRun)

	if !swapRan {
		testContext.Fatal("the evaluation did not hash through the inspected-file path: the swap never ran")
	}
	if len(stale) != 0 || unverifiableCount != 1 {
		testContext.Errorf("stale=%+v unverifiable=%d, want the swapped file to be unverifiable", stale, unverifiableCount)
	}
}
