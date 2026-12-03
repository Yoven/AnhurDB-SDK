package core

// file_refs_path_walk.go — inspect a STORED path one component at a time, never
// following a symlink below the root. One domain: "does this stored path exist, is it
// gone, or can that not be said without leaving the root".
//
// Junior Tip [why not os.Stat on the whole path — security review, 2026-12-03]: the
// evaluation used to os.Stat the stored path first and only later (just before hashing)
// test that it does not leave the root through a symlink. os.Stat FOLLOWS symlinks. With
// a symlink already in the project — `vendor -> ~/.ssh`, say — a stored ref
// `vendor/id_ed25519` was stat'ed outside the root, and the two answers differed:
// "removed" when the file did not exist, silence when it did. That difference is an
// oracle for the existence of files outside the project. Lexical containment
// (validatedRefPath) cannot see it, because `vendor/id_ed25519` IS lexically inside.
//
// Junior Tip [Lstat each component, top-down]: os.Lstat does not follow the LAST
// component, and every earlier component has already been proven to be a real
// directory, so no call here can touch anything outside the root. The first symlink
// ends the walk as "unverifiable" — the same answer whether its target exists or not,
// so nothing leaks. The price: a file reached through a symlink INSIDE the repository
// (or a file that is itself a symlink) is unverifiable too. Unverifiable is silent,
// never wrong, and resolving the link to tell the two cases apart would mean touching
// its target, which is exactly what this walk exists to avoid.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// storedPathState is what the walk learned about a stored path.
type storedPathState int

const (
	// storedPathUnverifiable: a component is a symlink, or could not be inspected.
	storedPathUnverifiable storedPathState = iota
	// storedPathMissing: a component does not exist, and nothing outside the root was touched to learn it.
	storedPathMissing
	// storedPathPresent: every component exists and none is a symlink.
	storedPathPresent
)

// inspectStoredPath walks from cleanRoot down to absolutePath and reports its state,
// plus the file info of the last component when it is present.
//
// Both arguments must already be validated: absolutePath is the cleaned join that
// validatedRefPath proved strictly inside cleanRoot, and cleanRoot passed trustsRoot.
func inspectStoredPath(cleanRoot string, absolutePath string) (storedPathState, os.FileInfo) {
	relativePath, relativeError := filepath.Rel(cleanRoot, absolutePath)
	if relativeError != nil || relativePath == "." || strings.HasPrefix(relativePath, "..") {
		return storedPathUnverifiable, nil
	}
	currentPath := cleanRoot
	var componentInfo os.FileInfo
	for _, pathComponent := range strings.Split(relativePath, string(filepath.Separator)) {
		currentPath = filepath.Join(currentPath, pathComponent)
		var inspectError error
		componentInfo, inspectError = os.Lstat(currentPath)
		if inspectError != nil {
			if errors.Is(inspectError, fs.ErrNotExist) {
				return storedPathMissing, nil
			}
			return storedPathUnverifiable, nil // ENOTDIR, EACCES…: cannot be said
		}
		if componentInfo.Mode()&os.ModeSymlink != 0 {
			return storedPathUnverifiable, nil
		}
	}
	return storedPathPresent, componentInfo
}
