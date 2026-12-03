"""Comparing STORED file refs with the disk of now (read side).

One domain: "given the refs AnhurDB returned, which of these files differ — without
ever trusting the stored data". Port of ``evaluateFileRefs`` and ``parseFileRefs``
in ``plugins/core``. The trust rule lives in ``file_refs_trust``; the write side in
``file_refs``; where a memory's refs come from (parent episodic lookup) in
``recall_file_refs``.
"""

from __future__ import annotations

import json
import os
import stat
from dataclasses import dataclass
from typing import Any, List, Optional, Tuple

from .file_refs import (
    FILE_REFS_METADATA_KEY,
    MAX_FILE_REF_HASH_BYTES,
    MAX_FILE_REFS_PER_DELTA,
    FileRef,
)
from .file_refs_path_walk import (
    STORED_PATH_MISSING,
    STORED_PATH_PRESENT,
    hash_inspected_file,
    inspect_stored_path,
)
from .file_refs_paths import clean_path
from .file_refs_trust import FileRefCheckRun, validated_ref_path

# The two reasons a memory is flagged.
STALE_REASON_CHANGED = "changed"
STALE_REASON_REMOVED = "removed"


@dataclass(frozen=True)
class StaleFile:
    """One file that was edited when a memory was written and differs now."""

    display_path: str  # the ref's relative path, already validated
    reason: str  # STALE_REASON_CHANGED or STALE_REASON_REMOVED


def _string_field(raw_ref: dict, key: str) -> Optional[str]:
    """A ref string field; ``""`` when absent or null; ``None`` when the wrong type."""
    raw_value = raw_ref.get(key)
    if raw_value is None:
        return ""
    return raw_value if isinstance(raw_value, str) else None


def parse_file_refs(raw_metadata: Any) -> List[FileRef]:
    """Decode ``metadata.file_refs`` from a record's metadata JSON string.

    Any problem — empty metadata, not an object, wrong shape — yields ``[]``: stored
    data is untrusted and a malformed ref must never become an error in the prompt
    path. One wrong-typed entry discards the whole list (Go's ``json.Unmarshal``
    fails the same way), and the result is capped at ``MAX_FILE_REFS_PER_DELTA``.
    """
    if not isinstance(raw_metadata, str) or not raw_metadata:
        return []
    try:
        metadata_object = json.loads(raw_metadata)
    except ValueError:
        return []
    if not isinstance(metadata_object, dict):
        return []
    raw_refs = metadata_object.get(FILE_REFS_METADATA_KEY)
    if not isinstance(raw_refs, list):
        return []
    refs: List[FileRef] = []
    for raw_ref in raw_refs:
        if not isinstance(raw_ref, dict):
            return []
        root = _string_field(raw_ref, "root")
        path = _string_field(raw_ref, "path")
        digest = _string_field(raw_ref, "sha256")
        upload_record_id = raw_ref.get("upload_record_id")
        if upload_record_id is None:
            upload_record_id = 0
        if root is None or path is None or digest is None:
            return []
        if isinstance(upload_record_id, bool) or not isinstance(upload_record_id, int):
            return []
        refs.append(FileRef(root=root, path=path, sha256=digest, upload_record_id=upload_record_id))
    return refs[:MAX_FILE_REFS_PER_DELTA]


def evaluate_file_refs(refs: List[FileRef], check_run: FileRefCheckRun) -> Tuple[List[StaleFile], int]:
    """Compare each ref with the disk; return the stale files and the unverifiable count.

    Junior Tip [unverifiable is NOT stale]: a ref whose root is not a directory on
    this machine was written elsewhere (another computer, a repo not checked out
    here). Calling that "changed" would flag every memory a laptop wrote when read
    from a desktop, and a warning that fires everywhere teaches the model to ignore
    it. Only "I looked at this machine's file and it differs, or is gone" earns a flag.
    """
    stale_files: List[StaleFile] = []
    unverifiable_count = 0
    for ref in refs:
        absolute_path = validated_ref_path(ref)
        if absolute_path is None:
            unverifiable_count += 1
            continue
        # BEFORE any stat on a stored path — see FileRefCheckRun.trusts_root.
        if not check_run.trusts_root(clean_path(ref.root)):
            unverifiable_count += 1
            continue
        try:
            root_is_directory = stat.S_ISDIR(os.stat(ref.root).st_mode)
        except (OSError, ValueError):
            root_is_directory = False
        if not root_is_directory:
            unverifiable_count += 1
            continue
        # Component by component, never through a symlink — see file_refs_path_walk.
        path_state, file_info = inspect_stored_path(clean_path(ref.root), absolute_path)
        if path_state == STORED_PATH_MISSING:
            stale_files.append(StaleFile(display_path=ref.path, reason=STALE_REASON_REMOVED))
            continue
        if path_state != STORED_PATH_PRESENT or file_info is None:
            unverifiable_count += 1
            continue
        if not stat.S_ISREG(file_info.st_mode) or file_info.st_size > MAX_FILE_REF_HASH_BYTES:
            unverifiable_count += 1
            continue
        current_hash = check_run.hash_by_path.get(absolute_path)
        if current_hash is None:
            if file_info.st_size > check_run.remaining_bytes:
                unverifiable_count += 1
                continue
            try:
                # Through the inspected descriptor, never by name again — see hash_inspected_file.
                hash_inspected = check_run.hash_override or hash_inspected_file
                current_hash = hash_inspected(absolute_path, file_info, MAX_FILE_REF_HASH_BYTES)
            except (OSError, ValueError):
                unverifiable_count += 1
                continue
            check_run.remaining_bytes -= file_info.st_size
            check_run.hash_by_path[absolute_path] = current_hash
        if current_hash != ref.sha256.lower():
            stale_files.append(StaleFile(display_path=ref.path, reason=STALE_REASON_CHANGED))
    return stale_files, unverifiable_count
