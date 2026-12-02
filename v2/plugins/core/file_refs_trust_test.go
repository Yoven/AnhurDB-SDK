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

// Second security review, 2026-12-02: a session started in the home directory (or "/")
// has "everything" below its cwd, so "below the cwd" must not make ~/.ssh a trusted root.
func TestAHomeOrRootWorkingDirectoryTrustsNothing(testContext *testing.T) {
	fakeHome := filepath.Join(resolvedTempDir(testContext), "home", "user")
	writeTestFile(testContext, filepath.Join(fakeHome, ".ssh", "id_ed25519"), "private key")
	writeTestFile(testContext, filepath.Join(fakeHome, "project", ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(fakeHome, "project", "main.go"), "now")
	testContext.Setenv("HOME", fakeHome)

	// filepath.Dir(fakeHome) plays "/home": an ANCESTOR of the home directory.
	for _, workingDirectory := range []string{fakeHome, filepath.Dir(fakeHome), "/"} {
		checkRun := newFileRefCheckRun(workingDirectory)
		stale, unverifiableCount := evaluateFileRefs([]fileRef{
			{Root: filepath.Join(fakeHome, ".ssh"), Path: "id_ed25519", SHA256: hexSHA256Of("guess")},
			{Root: filepath.Join(fakeHome, ".ssh"), Path: "absent_key", SHA256: hexSHA256Of("guess")},
			{Root: filepath.Join(fakeHome, "project"), Path: "main.go", SHA256: hexSHA256Of("before")},
		}, checkRun)
		if len(stale) != 0 || unverifiableCount != 3 {
			testContext.Errorf("cwd=%s: stale=%+v unverifiable=%d, want nothing stale and 3 unverifiable", workingDirectory, stale, unverifiableCount)
		}
	}

	// The same project IS checked once the session works inside it.
	stale, _ := evaluateFileRefs([]fileRef{
		{Root: filepath.Join(fakeHome, "project"), Path: "main.go", SHA256: hexSHA256Of("before")},
	}, newFileRefCheckRun(filepath.Join(fakeHome, "project")))
	if len(stale) != 1 {
		testContext.Errorf("from inside the project: stale=%+v, want main.go changed", stale)
	}
}

// Second security review, 2026-12-02: "<cwd>/link" is lexically below the cwd, but when
// "link" is a symlink to a directory outside the working tree the root is NOT ours.
func TestASymlinkedRootThatLeavesTheWorkingTreeIsNotTrusted(testContext *testing.T) {
	workspace := resolvedTempDir(testContext)
	sessionDirectory := filepath.Join(workspace, "session")
	outsideDirectory := filepath.Join(workspace, "outside")
	writeTestFile(testContext, filepath.Join(sessionDirectory, "kept.go"), "kept")
	writeTestFile(testContext, filepath.Join(outsideDirectory, "secret.txt"), "secret")
	escapingLink := filepath.Join(sessionDirectory, "link")
	if linkError := os.Symlink(outsideDirectory, escapingLink); linkError != nil {
		testContext.Skipf("symlinks unavailable: %v", linkError)
	}
	checkRun := newFileRefCheckRun(sessionDirectory)

	if checkRun.trustsRoot(escapingLink) {
		testContext.Error("a root that resolves outside the working tree was trusted")
	}
	stale, unverifiableCount := evaluateFileRefs([]fileRef{
		{Root: escapingLink, Path: "secret.txt", SHA256: hexSHA256Of("guess")},
		{Root: escapingLink, Path: "absent.txt", SHA256: hexSHA256Of("guess")},
	}, checkRun)
	if len(stale) != 0 || unverifiableCount != 2 {
		testContext.Errorf("stale=%+v unverifiable=%d, want nothing stale and 2 unverifiable", stale, unverifiableCount)
	}
	if len(checkRun.hashByPath) != 0 {
		testContext.Errorf("a file outside the working tree was hashed: %v", checkRun.hashByPath)
	}
}

// Gate 1 is text only. Nothing here exists on disk on purpose: the answer must not
// depend on (or cause) any access to the stored path.
func TestIsLexicallyTiedToAnchorNeedsNoDisk(testContext *testing.T) {
	checkRun := &fileRefCheckRun{lexicalAnchors: []string{"/nonexistent-anchor/projects/anhur"}}
	testCases := []struct {
		root     string
		wantTied bool
	}{
		{root: "/nonexistent-anchor/projects/anhur", wantTied: true},
		{root: "/nonexistent-anchor/projects/anhur/sdk", wantTied: true},
		{root: "/nonexistent-anchor/projects", wantTied: true},
		{root: "/nonexistent-anchor/projects/anhur-other", wantTied: false},
		{root: "/net/some-host/share", wantTied: false},
		{root: "/etc", wantTied: false},
	}
	for _, testCase := range testCases {
		if tied := checkRun.isLexicallyTiedToAnchor(testCase.root); tied != testCase.wantTied {
			testContext.Errorf("isLexicallyTiedToAnchor(%s) = %v, want %v", testCase.root, tied, testCase.wantTied)
		}
	}
}

// Third security review, 2026-12-02: a "repository" at an ancestor of the home directory
// (a .git in /home) contains the cwd of every project, so it must never be a root.
func TestAnAncestorOfHomeIsNeverARoot(testContext *testing.T) {
	homeParent := filepath.Join(resolvedTempDir(testContext), "home")
	fakeHome := filepath.Join(homeParent, "user")
	projectDirectory := filepath.Join(fakeHome, "project")
	writeTestFile(testContext, filepath.Join(homeParent, ".git", "HEAD"), "ref")
	writeTestFile(testContext, filepath.Join(fakeHome, ".ssh", "id_ed25519"), "private key")
	writeTestFile(testContext, filepath.Join(projectDirectory, "main.go"), "now")
	testContext.Setenv("HOME", fakeHome)
	checkRun := newFileRefCheckRun(projectDirectory)

	if checkRun.trustsRoot(homeParent) {
		testContext.Error("an ancestor of the home directory was trusted as the repository containing the cwd")
	}
	stale, unverifiableCount := evaluateFileRefs([]fileRef{
		{Root: homeParent, Path: "user/.ssh/id_ed25519", SHA256: hexSHA256Of("guess")},
		{Root: homeParent, Path: "user/.ssh/absent_key", SHA256: hexSHA256Of("guess")},
	}, checkRun)
	if len(stale) != 0 || unverifiableCount != 2 {
		testContext.Errorf("stale=%+v unverifiable=%d, want nothing stale and 2 unverifiable", stale, unverifiableCount)
	}
	// The same directory reached through a symlink INSIDE the project: the text says
	// "below the cwd", the resolved path says "an ancestor of home". The resolved one wins.
	upwardLink := filepath.Join(projectDirectory, "uplink")
	if linkError := os.Symlink(homeParent, upwardLink); linkError != nil {
		testContext.Skipf("symlinks unavailable: %v", linkError)
	}
	if checkRun.trustsRoot(upwardLink) {
		testContext.Error("a symlink that resolves to an ancestor of the home directory was trusted")
	}
	// The project itself is still checked from inside it.
	stale, _ = evaluateFileRefs([]fileRef{{Root: projectDirectory, Path: "main.go", SHA256: hexSHA256Of("before")}}, checkRun)
	if len(stale) != 1 {
		testContext.Errorf("the project's own file: stale=%+v, want main.go changed", stale)
	}
}
