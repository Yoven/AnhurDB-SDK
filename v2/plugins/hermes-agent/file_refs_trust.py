"""The trust rule: which directories a stored ref may make us look at.

One domain: "given a ref that came back from AnhurDB (UNTRUSTED), may the disk be
touched for it at all". This is security code, ported rule by rule and in the same
order as ``plugins/core/file_refs_evaluate.go`` (``newFileRefCheckRun``,
``containsHome``, ``isLexicallyTiedToAnchor``, ``trustsRoot``, ``resolvesInsideRoot``,
``validatedRefPath``). The same rule decides what may LEAVE the machine as a
document attachment (``document_upload_rules``), so the plugin has one definition
of "the session's project". Comparing refs with the disk is ``file_refs_evaluate``.
"""

from __future__ import annotations

import os
import re
import unicodedata
from dataclasses import dataclass, field
from typing import Callable, Dict, List, Optional

from .file_refs import FileRef
from .file_refs_paths import (
    clean_path,
    is_filesystem_root,
    is_strictly_inside,
    resolve_symlinks,
)

# A stored relative path is rendered into the model's context, so an absurdly
# long one is rejected instead of truncated (200 runes, same as Go).
MAX_FILE_REF_DISPLAY_RUNES = 200

# Bytes ONE check run may hash across all refs (64 MiB).
#
# Junior Tip [the per-file cap is not enough]: 4 candidates x 50 refs x 32 MiB is
# 6.4 GiB of hashing if stored refs point at large files — tens of seconds in
# front of the user's turn. Honest refs are source files (kilobytes), so the
# bound is never reached by honest data. It is a bound on BYTES, not on a hash
# count, because a cold disk is I/O-bound.
MAX_FILE_REF_HASH_BYTES_PER_RUN = 64 << 20

_SHA256_HEX_PATTERN = re.compile(r"[0-9a-fA-F]{64}")


@dataclass
class FileRefCheckRun:
    """State one recall (or one upload phase) shares across every ref it evaluates.

    ``lexical_anchors`` are the working directory as given and with symlinks
    resolved; empty means no root is trusted. ``hash_by_path`` caches hashes so a
    file named by many refs is read once; ``remaining_bytes`` is the hash budget.
    """

    lexical_anchors: List[str] = field(default_factory=list)
    resolved_anchor: str = ""
    home_directories: List[str] = field(default_factory=list)
    hash_by_path: Dict[str, str] = field(default_factory=dict)
    remaining_bytes: int = MAX_FILE_REF_HASH_BYTES_PER_RUN
    # None = hash_inspected_file. Set only by tests, to stand in the gap between the walk
    # and the hash (that gap cannot be hit on purpose from outside).
    hash_override: Optional[Callable[[str, os.stat_result, int], str]] = None

    def contains_home(self, cleaned_path: str) -> bool:
        """True when a cleaned path is the home directory or one of its ancestors.

        Junior Tip [why ancestors too — third security review, 2026-12-02]:
        refusing only ``/`` and the home directory left ``/home`` open: a session
        started there had ``~/.ssh`` "below its cwd", and a repository at ``/home``
        would "contain the cwd" of every project. Anything that CONTAINS the home
        directory contains every private file under it.
        """
        for home_directory in self.home_directories:
            if cleaned_path == home_directory or is_strictly_inside(cleaned_path, home_directory):
                return True
        return False

    def is_lexically_tied_to_anchor(self, cleaned_root: str) -> bool:
        """Gate 1: by path TEXT alone, is the root at, below or above the working directory?

        Performs no disk access, and that is its whole purpose: a "no" here keeps a
        stored ``/net/host/share`` from ever being stat'ed.
        """
        for lexical_anchor in self.lexical_anchors:
            if (
                cleaned_root == lexical_anchor
                or is_strictly_inside(lexical_anchor, cleaned_root)
                or is_strictly_inside(cleaned_root, lexical_anchor)
            ):
                return True
        return False

    def trusts_root(self, cleaned_root: str) -> bool:
        """Decide whether a ref's root is a place this session may look at.

        Junior Tip [the stored root is attacker-controlled — security reviews
        2026-12-02]: the root comes from the tenant. If any absolute root were
        accepted, a stored ``{root: "/etc", path: "shadow"}`` would make this code
        stat and hash files anywhere, and the resulting "removed"/"differs" note is
        an oracle for their existence and content (a root under ``/net`` would even
        reach out over the network). So a root is used only when tied to the
        directory the session ALREADY works in: (a) the working directory or
        something below it, or (b) a repository (holds ``.git``) containing it.

        Junior Tip [two gates, in this order]: gate 1 is TEXT only. Gate 2 repeats
        the test on the RESOLVED paths, because the text can lie: ``<cwd>/link`` is
        lexically below the cwd, but if ``link`` points at ``/etc`` the real
        directory is outside. Gate 2 resolves symlinks (a disk access), so it may
        only run after gate 1.

        The price: a memory about ANOTHER project, recalled from here, is
        unverifiable instead of checked. Unverifiable is silent, not wrong.
        """
        if not self.resolved_anchor or is_filesystem_root(cleaned_root) or self.contains_home(cleaned_root):
            return False
        if not self.is_lexically_tied_to_anchor(cleaned_root):
            return False
        resolved_root = resolve_symlinks(cleaned_root)
        if resolved_root is None or is_filesystem_root(resolved_root) or self.contains_home(resolved_root):
            return False
        if resolved_root == self.resolved_anchor or is_strictly_inside(self.resolved_anchor, resolved_root):
            return True
        if is_strictly_inside(resolved_root, self.resolved_anchor):
            return os.path.lexists(os.path.join(resolved_root, ".git"))
        return False


def _home_directories() -> List[str]:
    """The home directory as reported and resolved; never a trusted root.

    ``HOME`` first (what Go's ``os.UserHomeDir`` reads, and what tests point at a
    fake home); ``expanduser`` supplies the passwd entry only when ``HOME`` is unset.
    """
    reported_home = os.environ.get("HOME")
    if reported_home is None:
        reported_home = os.path.expanduser("~")
    if not reported_home or not os.path.isabs(reported_home):
        return []
    cleaned_home = clean_path(reported_home)
    home_directories = [cleaned_home]
    resolved_home = resolve_symlinks(cleaned_home)
    if resolved_home is not None and resolved_home != cleaned_home:
        home_directories.append(resolved_home)
    return home_directories


def new_file_ref_check_run(working_directory: str) -> FileRefCheckRun:
    """Start a run anchored at the session's working directory.

    Junior Tip [some working directories anchor NOTHING]: an empty or relative cwd
    means we do not know where the session works. A cwd that is the home directory
    or any ancestor of it (``/``, ``/home``) means "everything is below it" —
    ``~/.ssh``, ``~/.aws``, every other project — so "the root is below the cwd"
    would prove nothing there. The run then trusts no root and every ref is
    unverifiable: silent, never wrong.
    """
    check_run = FileRefCheckRun(home_directories=_home_directories())
    if not working_directory or not os.path.isabs(working_directory) or "\x00" in working_directory:
        return check_run
    cleaned_working_directory = clean_path(working_directory)
    # The cwd comes from the host, not from stored data, so resolving it is safe.
    resolved_working_directory = resolve_symlinks(cleaned_working_directory)
    if resolved_working_directory is None:
        return check_run
    for anchor_candidate in (cleaned_working_directory, resolved_working_directory):
        if is_filesystem_root(anchor_candidate) or check_run.contains_home(anchor_candidate):
            return check_run
    check_run.resolved_anchor = resolved_working_directory
    check_run.lexical_anchors = [cleaned_working_directory]
    if resolved_working_directory != cleaned_working_directory:
        check_run.lexical_anchors.append(resolved_working_directory)
    return check_run


def resolves_inside_root(root_directory: str, absolute_path: str) -> bool:
    """Repeat the containment test AFTER following symlinks.

    Junior Tip [lexical containment is not enough]: ``link/secret`` is lexically
    inside the root, but if ``link`` points at ``~/.ssh`` the code would hash a file
    outside the repository, and changed/unchanged would leak one bit about it per
    recall. Resolving BOTH sides matters: the root itself often sits under a
    symlinked path, and comparing a resolved file with an unresolved root would
    reject every honest ref.
    """
    resolved_root = resolve_symlinks(root_directory)
    resolved_path = resolve_symlinks(absolute_path)
    if resolved_root is None or resolved_path is None:
        return False
    return is_strictly_inside(resolved_root, resolved_path)


def validated_ref_path(ref: FileRef) -> Optional[str]:
    """Check a stored ref; return the absolute path to read, or ``None`` when unusable.

    ``None`` means the disk must not be touched for this ref.

    Junior Tip [stored data is untrusted — path traversal]: ``file_refs`` comes
    from anyone who ever wrote into the tenant. Joining ``path`` unchecked would let
    ``../../.ssh/x`` or an absolute path open and HASH files outside the repository.
    The containment test runs on the CLEANED join: a result that is not strictly
    inside the root escaped it or names the root itself.
    """
    if not os.path.isabs(ref.root) or "\x00" in ref.root:
        return None
    if not ref.path or len(ref.path) > MAX_FILE_REF_DISPLAY_RUNES:
        return None
    for path_character in ref.path:
        # Cc controls and Cf format characters (bidi overrides): the path is shown
        # to the model, and a newline or an invisible override could forge a line.
        if unicodedata.category(path_character) in ("Cc", "Cf"):
            return None
    if ref.path.startswith("/"):
        return None
    cleaned_root = clean_path(ref.root)
    joined_path = clean_path(cleaned_root + "/" + ref.path)
    if not is_strictly_inside(cleaned_root, joined_path):
        return None
    if _SHA256_HEX_PATTERN.fullmatch(ref.sha256) is None:
        return None
    return joined_path
