"""Path semantics shared by the file-reference modules (write and read side).

One domain: "what a path means" — Go ``filepath.Clean`` cleaning, strict
containment, the nearest repository root and symlink resolution. Nothing here
talks to AnhurDB and nothing hashes content. It exists so that the trust rule
(``file_refs_trust``), the fingerprinting (``file_refs``) and the document rules
(``document_upload_rules``) share ONE definition of each of these, instead of
three copies that drift (the same reasoning as the Go plugin's single
``isStrictlyInside``).

Everything is POSIX-only on purpose: the Hermes Agent targets Linux/macOS, and
the stored refs use ``/`` as the separator on every platform.
"""

from __future__ import annotations

import os
import posixpath
from typing import Callable, Optional


def clean_path(raw_path: str) -> str:
    """Clean a path the way Go's ``filepath.Clean`` does on POSIX.

    Junior Tip [why not just ``os.path.normpath``]: ``normpath`` keeps a leading
    double slash (``//etc`` stays ``//etc``) while Go collapses it to ``/etc``.
    A ref whose root differs only by that slash would be compared as a different
    directory by the two plugins; collapsing here keeps them identical.
    """
    normalized_path = posixpath.normpath(raw_path)
    if normalized_path.startswith("//"):
        normalized_path = "/" + normalized_path.lstrip("/")
    return normalized_path


def is_filesystem_root(cleaned_path: str) -> bool:
    """True when a cleaned absolute path has no parent (``/``)."""
    return posixpath.dirname(cleaned_path) == cleaned_path


def is_strictly_inside(directory: str, candidate_path: str) -> bool:
    """True when ``candidate_path`` is a descendant of ``directory`` (not equal).

    Both arguments must already be cleaned absolute paths. This is a text test:
    it never touches the disk.
    """
    if candidate_path == directory:
        return False
    directory_prefix = directory if directory.endswith("/") else directory + "/"
    return candidate_path.startswith(directory_prefix)


def find_repository_root(file_path: str) -> str:
    """Directory holding the nearest ``.git`` entry above ``file_path``, or ``""``.

    Junior Tip [.git may be a FILE]: a git worktree or submodule has a ``.git``
    FILE that points at the real directory. Testing only for a directory would
    classify every worktree as "no repository" and anchor its refs to a single
    subdirectory. ``lexists`` accepts a file, a directory or a symlink.
    """
    current_directory = posixpath.dirname(file_path)
    while True:
        if os.path.lexists(posixpath.join(current_directory, ".git")):
            return current_directory
        parent_directory = posixpath.dirname(current_directory)
        if parent_directory == current_directory:
            return ""
        current_directory = parent_directory


def resolve_symlinks(cleaned_path: str) -> Optional[str]:
    """Follow every symlink (``EvalSymlinks``); ``None`` when the path cannot be resolved.

    Junior Tip [strict, and three error types]: ``strict=True`` makes a missing
    component an error, like Go. A symlink loop raises ``OSError`` on current
    Pythons but ``RuntimeError`` on older ones, and an embedded NUL raises
    ``ValueError``; all three mean "cannot be proven", never "crash the hook".
    """
    try:
        return os.path.realpath(cleaned_path, strict=True)
    except (OSError, RuntimeError, ValueError):
        return None


def read_working_directory(working_directory_reader: Callable[[], str]) -> str:
    """Call the injectable working-directory reader; ``""`` when it cannot answer.

    Junior Tip [the cwd can vanish]: ``os.getcwd()`` raises ``FileNotFoundError``
    when the directory the process started in was deleted. An empty answer is
    already the documented "unknown working directory trusts nothing" case, so
    the failure degrades to silence instead of an exception on the turn path.
    """
    try:
        return str(working_directory_reader() or "")
    except (OSError, ValueError):
        return ""
