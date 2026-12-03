"""The write side as the provider sees it: snapshot, deliver, publish.

One domain: the three calls ``sync_turn`` makes around a delivered turn.

* ``snapshot_turn_file_refs`` — BEFORE any network call, fingerprint the files the
  turn edited.
* ``deliver_capturing_record_id`` — one chunk's delivery that also returns the id of
  the episodic it created.
* ``publish_turn_file_refs`` — AFTER delivery: upload documents, then ONE merge patch
  per record carrying the refs and the attachment ids.

Port of ``persist.go`` lines ~105-131 and ``file_refs.go`` (attach). Everything here
reports through ``log_line`` and NEVER raises: the turn is already delivered, so a
failure costs the validity check of this record, never the memory itself.
"""

from __future__ import annotations

import time
from typing import Any, Callable, List, Optional, Sequence, Tuple

from .delivery_retry import DeliveryOutcome, deliver_with_retry
from .document_upload import upload_edited_documents
from .file_refs import FileRef, fingerprint_edited_files
from .file_refs_collect import collect_edited_file_paths
from .file_refs_runtime import FileRefsGateway


def pause_between_attempts(seconds: float) -> None:
    """Sleep between retries. A module-level function so tests can silence it."""
    time.sleep(seconds)


def snapshot_turn_file_refs(
    messages: Optional[Sequence[Any]],
    working_directory: str,
    session_id: str,
    log_line: Callable[[str], None],
) -> List[FileRef]:
    """Collect the files this turn edited and fingerprint them NOW. Never raises.

    Junior Tip [hash BEFORE the network, 2026-12-02]: the hash describes the file
    right after this turn. Every network call after it (registration, ingest,
    retries) takes hundreds of milliseconds to seconds, and the user may edit the
    same file in that gap — a late hash would record a state the memory does NOT
    describe. This is why the provider calls this first, even though the refs are
    only used after delivery is confirmed.
    """
    try:
        collected = collect_edited_file_paths(messages, working_directory)
        if collected.relative_count or collected.unresolved_count:
            log_line(
                f"file-refs: {collected.relative_count} of {len(collected.paths) + collected.unresolved_count} "
                f"edited path(s) were relative and resolved against the working directory; "
                f"{collected.unresolved_count} dropped for lack of one (session={session_id})"
            )
        refs, skipped_count = fingerprint_edited_files(collected.paths)
        if skipped_count > 0:
            log_line(
                f"file-refs: {skipped_count} edited file(s) not fingerprinted "
                f"(missing, not regular, too big or over the cap) (session={session_id})"
            )
        return refs
    except Exception as snapshot_error:  # noqa: BLE001 — outermost boundary of this phase
        log_line(
            f"file-refs: snapshot failed open, no refs for this turn: "
            f"{type(snapshot_error).__name__}: {snapshot_error} (session={session_id})"
        )
        return []


def deliver_capturing_record_id(
    ingest_turn: Callable[[str, str], Optional[int]], session_id: str, chunk: str
) -> Tuple[DeliveryOutcome, Optional[int]]:
    """Deliver one chunk with the usual retry and return the created episodic id.

    Junior Tip [the id of the attempt that WORKED]: the closure runs up to three times
    and only a successful run assigns the id; a failed attempt raises before the
    assignment, so an id from an earlier attempt can never leak into a failure.
    """
    created_record_ids: List[Optional[int]] = [None]

    def attempt_delivery() -> None:
        created_record_ids[0] = ingest_turn(session_id, chunk)

    delivery_outcome = deliver_with_retry(attempt_delivery)
    return delivery_outcome, (created_record_ids[0] if delivery_outcome.delivered else None)


def publish_turn_file_refs(
    gateway: FileRefsGateway,
    session_id: str,
    working_directory: str,
    delivered_record_ids: Sequence[int],
    refs: Sequence[FileRef],
    log_line: Callable[[str], None],
) -> None:
    """Upload the edited documents, then attach the refs. Never raises.

    Call ONLY when every chunk of the turn was delivered directly: a turn replayed
    from the queue later must get no refs and no uploads, because the file on disk is
    no longer the file of that turn.
    """
    if not refs or not delivered_record_ids:
        return
    try:
        refs_with_attachments = upload_edited_documents(
            gateway, session_id, working_directory, delivered_record_ids, refs, log_line
        )
        attach_file_refs_to_records(gateway, session_id, delivered_record_ids, refs_with_attachments, log_line)
    except Exception as publish_error:  # noqa: BLE001 — outermost boundary of this phase
        log_line(
            f"file-refs: publish failed open: {type(publish_error).__name__}: {publish_error} (session={session_id})"
        )


def attach_file_refs_to_records(
    gateway: FileRefsGateway,
    session_id: str,
    record_ids: Sequence[int],
    refs: Sequence[FileRef],
    log_line: Callable[[str], None],
) -> None:
    """Attach the same refs to every episodic record of one turn.

    Coarse on purpose: we do not know which chunk edited which file.

    Junior Tip [stop at the first failure]: a failed PATCH has already burned its
    retries (~1.5 s of backoff). If the server refuses PATCH, the next record would
    burn the same time; the refs are a nice-to-have, the turn's time is not. One log
    line says how many records were left without refs.
    """
    if not refs:
        return
    for record_index, record_id in enumerate(record_ids):
        if not _attach_file_refs(gateway, session_id, record_id, refs, log_line):
            remaining_count = len(record_ids) - record_index - 1
            if remaining_count > 0:
                log_line(
                    f"file-refs: skipping {remaining_count} more record(s) of this delta after the failure "
                    f"above (session={session_id})"
                )
            return


def _attach_file_refs(
    gateway: FileRefsGateway,
    session_id: str,
    record_id: int,
    refs: Sequence[FileRef],
    log_line: Callable[[str], None],
) -> bool:
    """Merge-patch ``metadata.file_refs`` onto one record; True when attached. Logs one line."""
    if not refs or record_id <= 0:
        return True  # nothing to attach is not a failure
    patch_outcome = deliver_with_retry(
        lambda: gateway.patch_file_refs(record_id, refs, gateway.default_timeout_seconds),
        sleep=lambda wait_seconds: pause_between_attempts(wait_seconds),
    )
    if patch_outcome.error is not None:
        log_line(
            f"file-refs: NOT attached to record #{record_id} after {patch_outcome.attempts_made} attempt(s): "
            f"{patch_outcome.error} (session={session_id})"
        )
        return False
    log_line(f"file-refs: attached {len(refs)} ref(s) to record #{record_id} (session={session_id})")
    return True
