"""The file-reference record and its fingerprinting (write side).

One domain: "which content did this file have when the turn finished". A
``FileRef`` is ``{root, path, sha256, upload_record_id?}``, wire-identical to the
Go plugin's ``fileRef`` (``plugins/core/file_refs.go``): a memory written by
either plugin is checked by the other, so the JSON keys, the caps and the
``/``-separated relative path must stay byte-compatible.

Why it exists: a memory says "function X does Y" and the code changes later.
The fingerprint lets recall say "this file changed". Collecting the paths from
the host's messages lives in ``file_refs_collect``; comparing a stored ref with
the disk in ``file_refs_evaluate``; sending refs to AnhurDB in ``file_refs_sync``.
"""

from __future__ import annotations

import hashlib
import os
import stat
from dataclasses import dataclass
from typing import Any, Dict, List, Sequence, Tuple

from .file_refs_paths import find_repository_root

# metadata key under which the refs travel (same key as the Go plugin).
FILE_REFS_METADATA_KEY = "file_refs"

# Refs stored per turn. A turn that edits more than 50 files is a mass refactor;
# its memory would be flagged regardless, and the metadata column is not a place
# for an unbounded list.
MAX_FILE_REFS_PER_DELTA = 50

# Largest file hashed, on write and on check (32 MiB). Far above any source file;
# sha256 runs at hundreds of MB/s so it cannot stall a turn.
MAX_FILE_REF_HASH_BYTES = 32 << 20

_HASH_READ_BLOCK_BYTES = 1 << 20


@dataclass(frozen=True)
class FileRef:
    """One file a turn edited, with the content hash it had when the turn ended.

    Frozen so it is hashable: the read side de-duplicates refs through a set.
    ``upload_record_id`` is the root record id of the attachment uploaded for the
    file (0 = not uploaded); it is omitted from the wire form when 0, like Go's
    ``omitempty``.
    """

    root: str  # absolute repository root (dir holding .git) or the file's own directory
    path: str  # relative to root, "/"-separated
    sha256: str  # lowercase hex sha256 of the content at persist time
    upload_record_id: int = 0

    def to_wire(self) -> Dict[str, Any]:
        """JSON-ready dict with the same keys and key order as the Go struct."""
        wire_ref: Dict[str, Any] = {
            "root": self.root,
            "path": self.path,
            "sha256": self.sha256,
        }
        if self.upload_record_id:
            wire_ref["upload_record_id"] = self.upload_record_id
        return wire_ref


def hash_file_sha256(file_path: str) -> str:
    """Lowercase hex sha256 of a regular file of at most ``MAX_FILE_REF_HASH_BYTES``."""
    return hash_file_sha256_with_limit(file_path, MAX_FILE_REF_HASH_BYTES)


def hash_file_sha256_with_limit(file_path: str, max_bytes: int) -> str:
    """``hash_file_sha256`` with an explicit cap, so tests can cross it cheaply.

    Raises ``OSError`` for anything that cannot be fingerprinted (missing, not a
    regular file, over the cap, changed while opening, grew while reading).

    Junior Tip [stat BEFORE open, then verify the handle]: on the read side this
    path comes from STORED data, i.e. anything a writer put in the tenant. Opening
    a FIFO blocks forever and reading ``/dev/zero`` never ends. ``os.stat``
    refuses non-regular files before any open; the ``fstat`` on the opened handle
    closes the window where the path is swapped between the two calls; reading
    at most ``max_bytes + 1`` stops a file that grows while we read it.
    """
    path_info = os.stat(file_path)
    if not stat.S_ISREG(path_info.st_mode):
        raise OSError(f"{file_path} is not a regular file")
    if path_info.st_size > max_bytes:
        raise OSError(f"{file_path} is {path_info.st_size} bytes, over the {max_bytes} byte hashing cap")
    hasher = hashlib.sha256()
    with open(file_path, "rb") as opened_file:
        handle_info = os.fstat(opened_file.fileno())
        if not stat.S_ISREG(handle_info.st_mode) or handle_info.st_size > max_bytes:
            raise OSError(f"{file_path} changed type or size while being opened")
        remaining_bytes = max_bytes + 1
        while remaining_bytes > 0:
            block = opened_file.read(min(_HASH_READ_BLOCK_BYTES, remaining_bytes))
            if not block:
                break
            hasher.update(block)
            remaining_bytes -= len(block)
        if remaining_bytes <= 0:
            raise OSError(f"{file_path} grew past the {max_bytes} byte hashing cap while being read")
    return hasher.hexdigest()


def fingerprint_edited_files(file_paths: Sequence[str]) -> Tuple[List[FileRef], int]:
    """Hash each edited file NOW; return the refs and how many paths were skipped.

    Skipped = missing, not regular, too big, unreadable, or past
    ``MAX_FILE_REFS_PER_DELTA``. The root is the nearest ancestor holding an entry
    named ``.git`` (file or directory), else the file's own directory.
    """
    refs: List[FileRef] = []
    skipped_count = 0
    for file_path in file_paths:
        if len(refs) >= MAX_FILE_REFS_PER_DELTA:
            skipped_count += 1
            continue
        try:
            content_hash = hash_file_sha256(file_path)
        except (OSError, ValueError):
            skipped_count += 1
            continue
        root_directory = find_repository_root(file_path) or os.path.dirname(file_path)
        relative_path = os.path.relpath(file_path, root_directory)
        refs.append(FileRef(root=root_directory, path=relative_path.replace(os.sep, "/"), sha256=content_hash))
    return refs, skipped_count
