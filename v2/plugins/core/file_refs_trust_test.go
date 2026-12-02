package core

import (
	"os"
	"path/filepath"
	"testing"
)

// file_refs_trust_test.go — a regra "só olho onde a sessão já trabalha" (trustsRoot),
// nascida da revisão de segurança de 2026-12-02: o Root guardado é dado do tenant e não
// pode levar o hook a tocar caminhos fora do diretório de trabalho da sessão.

func TestTrustsRootOnlyWhereTheSessionWorks(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	sessionDirectory := filepath.Join(workspace, "projects", "anhur")
	repositoryBelow := filepath.Join(sessionDirectory, "sdk")
	repositoryAbove := filepath.Join(workspace, "projects")
	siblingProject := filepath.Join(workspace, "projects-other")
	plainAncestor := workspace // contains the session directory but is NOT a repository
	writeTestFile(testContext, filepath.Join(repositoryBelow, "main.go"), "below")
	writeTestFile(testContext, filepath.Join(repositoryAbove, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(siblingProject, ".git", "HEAD"), "ref")
	userHome, homeError := os.UserHomeDir()
	if homeError != nil {
		testContext.Skipf("no home directory: %v", homeError)
	}

	testCases := []struct {
		name             string
		workingDirectory string
		root             string
		wantTrusted      bool
	}{
		{name: "the working directory itself", workingDirectory: sessionDirectory, root: sessionDirectory, wantTrusted: true},
		{name: "a directory below the working directory", workingDirectory: sessionDirectory, root: repositoryBelow, wantTrusted: true},
		{name: "a repository that contains the working directory", workingDirectory: sessionDirectory, root: repositoryAbove, wantTrusted: true},
		{name: "an ancestor that is not a repository", workingDirectory: sessionDirectory, root: plainAncestor, wantTrusted: false},
		{name: "a sibling project, even though it is a repository", workingDirectory: sessionDirectory, root: siblingProject, wantTrusted: false},
		{name: "a system directory", workingDirectory: sessionDirectory, root: "/etc", wantTrusted: false},
		{name: "a network automount prefix", workingDirectory: sessionDirectory, root: "/net/some-host/share", wantTrusted: false},
		{name: "the filesystem root", workingDirectory: sessionDirectory, root: "/", wantTrusted: false},
		{name: "the home directory, even as the working directory", workingDirectory: userHome, root: userHome, wantTrusted: false},
		{name: "unknown working directory trusts nothing", workingDirectory: "", root: sessionDirectory, wantTrusted: false},
		{name: "relative working directory trusts nothing", workingDirectory: "projects/anhur", root: sessionDirectory, wantTrusted: false},
	}
	for _, testCase := range testCases {
		testContext.Run(testCase.name, func(subTest *testing.T) {
			checkRun := newFileRefCheckRun(testCase.workingDirectory)
			if trusted := checkRun.trustsRoot(filepath.Clean(testCase.root)); trusted != testCase.wantTrusted {
				subTest.Errorf("trustsRoot(%s) from %q = %v, want %v", testCase.root, testCase.workingDirectory, trusted, testCase.wantTrusted)
			}
		})
	}
}

// The existence oracle from the security review: a stored ref naming a file OUTSIDE the
// session's working tree must come back unverifiable — never "removed", never "changed" —
// whether or not the file exists, because either answer leaks something about that path.
func TestEvaluateFileRefsNeverAnswersAboutARootOutsideTheWorkingTree(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	sessionDirectory := filepath.Join(workspace, "session")
	foreignRepository := filepath.Join(workspace, "foreign")
	writeTestFile(testContext, filepath.Join(sessionDirectory, "kept.go"), "kept")
	writeTestFile(testContext, filepath.Join(foreignRepository, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(foreignRepository, "present.txt"), "present")
	refs := []fileRef{
		{Root: foreignRepository, Path: "present.txt", SHA256: hexSHA256Of("a guess that does not match")},
		{Root: foreignRepository, Path: "absent.txt", SHA256: hexSHA256Of("anything")},
		{Root: "/etc", Path: "hostname", SHA256: hexSHA256Of("anything")},
	}
	checkRun := newFileRefCheckRun(sessionDirectory)

	stale, unverifiableCount := evaluateFileRefs(refs, checkRun)

	if len(stale) != 0 {
		testContext.Errorf("stale = %+v, want none: an answer here is an oracle about a path outside the session", stale)
	}
	if unverifiableCount != len(refs) {
		testContext.Errorf("unverifiable = %d, want %d", unverifiableCount, len(refs))
	}
	if len(checkRun.hashByPath) != 0 {
		testContext.Errorf("a file outside the working tree was hashed: %v", checkRun.hashByPath)
	}
}
