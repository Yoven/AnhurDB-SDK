"""Turns the documents a turn edited into server-side attachments.

One domain: "at the end of a delivered turn, upload each edited DOCUMENT as an
attachment of the first episodic record the turn created, and remember the root
record id on its file_ref". Port of ``plugins/core/document_upload.go``. The rules
that decide WHICH files qualify are in ``document_upload_rules``; the single PATCH
that carries refs and ids to the records is ``file_refs_sync.attach_file_refs_to_records``.

Why: the file_refs hash says "this file changed since the memory was written"; the
attachment keeps WHAT the file said then.
"""

from __future__ import annotations

import time
from dataclasses import replace
from typing import Callable, Dict, List, Optional, Sequence

from .delivery_retry import deliver_with_retry
from .document_upload_rules import (
    MAX_DOCUMENT_UPLOAD_BYTES,
    SKIP_NOT_DOCUMENT,
    SKIP_OVER_DELTA_CAP,
    document_skip_reason_before_disk,
    document_skip_reason_for_location,
    format_document_skip_summary,
    go_base_name,
    read_document_for_upload,
)
from .file_refs import FileRef
from .file_refs_runtime import FileRefsGateway
from .file_refs_trust import FileRefCheckRun, new_file_ref_check_run
from .sdk_runtime import AnhurRuntimeError

# Uploads of one turn. More than five documents is a bulk rewrite; the next turn is
# another publish, and nothing here may stretch the end of the user's turn.
MAX_DOCUMENT_UPLOADS_PER_DELTA = 5

# Wall-clock cap on the WHOLE upload phase (10 s).
#
# Junior Tip [why the phase has its own budget]: the refs PATCH (the only thing that
# makes file_refs useful) runs AFTER the uploads. Without a budget, five slow uploads
# with retries could eat the time and the PATCH would never run — the attachments
# would exist on the server with no ref pointing at them. 10 s leaves room for the
# PATCH. After the deadline every attempt fails fast and every backoff sleeps zero.
DOCUMENT_UPLOAD_PHASE_BUDGET_SECONDS = 10.0


def pause_between_attempts(seconds: float) -> None:
    """Sleep between retries. A module-level function so tests can silence it."""
    time.sleep(seconds)


def upload_edited_documents(
    gateway: FileRefsGateway,
    session_id: str,
    working_directory: str,
    delivered_record_ids: Sequence[int],
    refs: Sequence[FileRef],
    log_line: Callable[[str], None],
    phase_budget_seconds: float = DOCUMENT_UPLOAD_PHASE_BUDGET_SECONDS,
) -> List[FileRef]:
    """Upload every qualifying document as an attachment of ``delivered_record_ids[0]``.

    Returns the refs, with ``upload_record_id`` filled for each file that was
    uploaded. Never changes delivery and never raises on a server failure: a skipped
    or failed upload leaves ``upload_record_id == 0``.

    Junior Tip [one anchor, the first record]: a long turn is split into several
    episodic chunks and we do not know which chunk talked about which file. The first
    record is a stable, deterministic home for the attachments; the refs PATCH sent
    to every record carries the ids, so the pointer is reachable from whichever
    record recall returns.

    Junior Tip [stop at the first failed upload]: a failed upload has already burned
    its retries (~1.5 s of backoff). A server refusing uploads would burn the same
    time on the next file; the attachments are a nice-to-have, the turn's time is not.
    """
    result_refs = list(refs)
    if not delivered_record_ids or not result_refs:
        return result_refs
    anchor_record_id = delivered_record_ids[0]
    phase_deadline = time.monotonic() + phase_budget_seconds

    def bounded_pause(wait_seconds: float) -> None:
        pause_between_attempts(min(wait_seconds, max(0.0, phase_deadline - time.monotonic())))

    # Junior Tip [built lazily]: the check run resolves symlinks on disk. A turn that
    # edited only code (the common case) never passes the text rules, so it never pays.
    check_run: Optional[FileRefCheckRun] = None
    skip_counts: Dict[str, int] = {}
    claimed_upload_slots = 0

    for ref_index, ref in enumerate(result_refs):
        skip_reason = document_skip_reason_before_disk(ref)
        if skip_reason:
            skip_counts[skip_reason] = skip_counts.get(skip_reason, 0) + 1
            continue
        if check_run is None:
            check_run = new_file_ref_check_run(working_directory)
        absolute_path, location_reason = document_skip_reason_for_location(check_run, ref)
        if absolute_path is None:
            skip_counts[location_reason] = skip_counts.get(location_reason, 0) + 1
            continue
        # Junior Tip [the cap is checked BEFORE the read, and claims its slot there]:
        # the cap bounds disk reads and network calls alike. A candidate that gets a
        # slot but then fails to read still spends it; otherwise five unreadable files
        # followed by more would let one turn read an unbounded number of files.
        if claimed_upload_slots >= MAX_DOCUMENT_UPLOADS_PER_DELTA:
            skip_counts[SKIP_OVER_DELTA_CAP] = skip_counts.get(SKIP_OVER_DELTA_CAP, 0) + 1
            continue
        claimed_upload_slots += 1
        content_bytes, read_reason = read_document_for_upload(absolute_path, ref.sha256, MAX_DOCUMENT_UPLOAD_BYTES)
        if content_bytes is None:
            skip_counts[read_reason] = skip_counts.get(read_reason, 0) + 1
            continue

        # The ref passed validated_ref_path above, so its name has no control characters
        # and is safe to print.
        base_name = go_base_name(ref.path)
        uploaded_record_ids: List[int] = []

        def attempt_upload(pinned_content: bytes = content_bytes, pinned_name: str = base_name) -> None:
            remaining_seconds = phase_deadline - time.monotonic()
            if remaining_seconds <= 0:
                raise AnhurRuntimeError("the upload phase budget is spent")
            uploaded_record_ids[:] = [
                gateway.upload_document(
                    pinned_name,
                    pinned_content,
                    session_id,
                    anchor_record_id,
                    min(remaining_seconds, gateway.default_timeout_seconds),
                )
            ]

        upload_outcome = deliver_with_retry(attempt_upload, sleep=bounded_pause)
        failure_text = ""
        if upload_outcome.error is not None:
            failure_text = str(upload_outcome.error)
        elif not uploaded_record_ids or uploaded_record_ids[0] <= 0:
            # Accepted without a root id: nothing to point at, and retrying would duplicate.
            failure_text = "the server accepted the upload but returned no record id"
        if failure_text:
            log_line(
                f"file-upload: NOT uploaded {base_name} after {upload_outcome.attempts_made} attempt(s): "
                f"{failure_text} (session={session_id})"
            )
            break
        result_refs[ref_index] = replace(ref, upload_record_id=uploaded_record_ids[0])
        log_line(
            f"file-upload: uploaded {base_name} ({len(content_bytes)} bytes) as record "
            f"#{uploaded_record_ids[0]} attached to #{anchor_record_id} (session={session_id})"
        )
    _log_document_skip_summary(log_line, session_id, skip_counts)
    return result_refs


def _log_document_skip_summary(log_line: Callable[[str], None], session_id: str, skip_counts: Dict[str, int]) -> None:
    """Write the single summary line, unless the only skips are not_document.

    A turn that edited only code would otherwise log on every turn.
    """
    summary, total_skipped = format_document_skip_summary(skip_counts)
    if total_skipped == skip_counts.get(SKIP_NOT_DOCUMENT, 0):
        return
    log_line(f"file-upload: skipped {total_skipped} ({summary}) (session={session_id})")
