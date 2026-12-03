"""Staleness annotation of recalled memories (read side of the file refs).

One domain: "for each memory ``prefetch`` is about to inject, find the conversation
turn it was born from and mark it when that turn's edited files changed on disk
since". Port of ``plugins/core/turn_recall_file_refs.go``. The write side is
``file_refs_sync``; the comparison with the disk is ``file_refs_evaluate``; how the
mark is printed is ``stale_warning``.

Fails OPEN, always: any problem here yields a block without warnings and one log
line. This code never delays or breaks the user's prompt beyond the time prefetch has
left.
"""

from __future__ import annotations

import time
from typing import Any, Callable, Dict, List, Sequence, Set, Tuple

from .file_refs import FileRef
from .file_refs_evaluate import StaleFile, evaluate_file_refs, parse_file_refs
from .file_refs_runtime import FileRefsGateway
from .file_refs_trust import new_file_ref_check_run
from .sdk_runtime import AnhurRuntimeError

# Episodic ids looked up in one prefetch. A few hits with a few dozen related ids stay
# far below it; the cap only bounds a pathological record whose related_ids is huge.
MAX_FILE_REF_PARENT_IDS = 200

# Longest the parent lookup may take (1.5 s), on top of "what is left of the prefetch
# timeout". The Go plugin measured p50 0.3-0.4 s for this query, with the tail between
# 1.2 and 1.4 s.
FILE_REF_LOOKUP_BUDGET_SECONDS = 1.5

# Record types that summarize MANY chunks and are never checked.
#
# Junior Tip [consolidated/hub/router are skipped in this version]: they are born
# from many chunks of many sessions, so the union of their chunks' refs would name most
# of the repository and flag nearly every recall. A flag that fires on everything
# carries no information. Revisit only with the flag-rate numbers from the stats line.
SUMMARY_RECORD_TYPES = frozenset({"consolidated", "hub", "router"})


def is_summary_record_type(record_type: str) -> bool:
    """True for the types that summarize many chunks (never checked)."""
    return record_type in SUMMARY_RECORD_TYPES


def collect_satellite_parent_ids(hits: Sequence[Dict[str, Any]]) -> List[int]:
    """Union of the related ids of every satellite hit, de-duplicated, capped at 200.

    A satellite is a hit that is neither episodic nor a summary type (fact, decision,
    risk, ...). First-seen order is kept so the cap is deterministic.
    """
    parent_ids: List[int] = []
    seen_ids: Set[int] = set()
    for hit in hits:
        hit_type = str(hit.get("type", "") or "")
        if hit_type == "episodic" or is_summary_record_type(hit_type):
            continue
        for related_id in hit.get("related_ids") or []:
            if not isinstance(related_id, int) or isinstance(related_id, bool) or related_id <= 0:
                continue
            if len(parent_ids) >= MAX_FILE_REF_PARENT_IDS or related_id in seen_ids:
                continue
            seen_ids.add(related_id)
            parent_ids.append(related_id)
    return parent_ids


def refs_for_hit(hit: Dict[str, Any], parent_records: Dict[int, Tuple[str, List[FileRef]]]) -> List[FileRef]:
    """The refs that describe where this hit came from.

    Junior Tip [the parent is "episodic AND same session", not just "related"]:
    ``related_ids`` also holds cross-session links — other facts, episodics of OTHER
    conversations. Taking every related episodic would flag a memory because an
    unrelated conversation edited a file. The satellite's own parent is the related
    episodic whose session uuid equals the satellite's; that equality is what ties
    the memory to the chunk that edited the file.
    """
    hit_type = str(hit.get("type", "") or "")
    if is_summary_record_type(hit_type):
        return []
    if hit_type == "episodic":
        return parse_file_refs(hit.get("metadata"))
    hit_session = str(hit.get("session", "") or "")
    if not hit_session:
        return []
    union_refs: List[FileRef] = []
    seen_refs: Set[FileRef] = set()
    for related_id in hit.get("related_ids") or []:
        parent = parent_records.get(related_id) if isinstance(related_id, int) else None
        if parent is None or parent[0] != hit_session:
            continue
        for parent_ref in parent[1]:
            if parent_ref in seen_refs:
                continue
            seen_refs.add(parent_ref)
            union_refs.append(parent_ref)
    return union_refs


def _fetch_parent_records(
    gateway: FileRefsGateway, parent_ids: List[int], timeout_seconds: float
) -> Dict[int, Tuple[str, List[FileRef]]]:
    """Run the ONE lookup and reduce each episodic to ``(session uuid, parsed refs)``."""
    fetched_records = gateway.fetch_episodics(parent_ids, timeout_seconds)
    parent_records: Dict[int, Tuple[str, List[FileRef]]] = {}
    for fetched_record in fetched_records:
        parent_records[fetched_record["id"]] = (
            str(fetched_record.get("uuid", "") or ""),
            parse_file_refs(fetched_record.get("metadata")),
        )
    return parent_records


def annotate_stale_hits(
    gateway: FileRefsGateway,
    hits: List[Dict[str, Any]],
    working_directory: str,
    deadline_monotonic: float,
    log_line: Callable[[str], None],
) -> None:
    """Set ``hit["stale_files"]`` on the hits whose source turn edited a changed file.

    ``deadline_monotonic`` is the end of ``prefetch_timeout_seconds``; the lookup gets
    what is left of it (never more than 1.5 s) and the evaluation stops at it. On any
    error or timeout nothing is attached: the block comes out exactly as without the
    feature, plus one log line. Hits are only mutated after everything succeeded, so a
    failure halfway cannot leave a partial annotation.

    Junior Tip [one lookup for all satellites]: a fact/decision/risk does not carry
    the refs — the episodic of the turn it came from does. The satellite points at its
    parent in ``related_ids`` (together with links to OTHER sessions that do not help),
    so the ids of all satellites are unioned and ONE query filters ``type=episodic``.
    One query per hit would multiply the measured latency by the number of hits inside
    a prefetch that runs inline on the user's turn.
    """
    if not hits:
        return
    try:
        stale_by_hit_index, stats_line = _evaluate_hits(gateway, hits, working_directory, deadline_monotonic, log_line)
    except Exception as annotation_error:  # noqa: BLE001 — outermost boundary of this phase
        log_line(f"turn-recall: file-refs failed open: {type(annotation_error).__name__}: {annotation_error}")
        return
    for hit_index, stale_files in stale_by_hit_index.items():
        hits[hit_index]["stale_files"] = stale_files
    log_line(stats_line)


def _evaluate_hits(
    gateway: FileRefsGateway,
    hits: List[Dict[str, Any]],
    working_directory: str,
    deadline_monotonic: float,
    log_line: Callable[[str], None],
) -> Tuple[Dict[int, List[StaleFile]], str]:
    """Look up the parents, evaluate every hit's refs, and build the stats line."""
    parent_ids = collect_satellite_parent_ids(hits)
    lookup_label = "skipped"
    parent_records: Dict[int, Tuple[str, List[FileRef]]] = {}
    if parent_ids:
        lookup_budget = min(FILE_REF_LOOKUP_BUDGET_SECONDS, deadline_monotonic - time.monotonic())
        lookup_started_at = time.monotonic()
        try:
            if lookup_budget <= 0:
                raise TimeoutError("no prefetch time left for the lookup")
            parent_records = _fetch_parent_records(gateway, parent_ids, lookup_budget)
            lookup_label = f"{(time.monotonic() - lookup_started_at) * 1000:.0f}ms"
        except (AnhurRuntimeError, TimeoutError, KeyError, TypeError) as lookup_error:
            # Only the satellites' refs are lost; episodics still read their own metadata.
            lookup_label = "failed"
            log_line(
                f"turn-recall: file-refs lookup failed open after "
                f"{(time.monotonic() - lookup_started_at) * 1000:.0f}ms "
                f"(budget {max(lookup_budget, 0):.1f}s): {type(lookup_error).__name__}: {lookup_error}"
            )

    check_run = new_file_ref_check_run(working_directory)
    stale_by_hit_index: Dict[int, List[StaleFile]] = {}
    with_refs_count = 0
    unverifiable_total = 0
    for hit_index, hit in enumerate(hits):
        if time.monotonic() > deadline_monotonic:
            log_line("turn-recall: file-refs evaluation stopped at the prefetch deadline")
            break
        refs = refs_for_hit(hit, parent_records)
        if not refs:
            continue
        with_refs_count += 1
        stale_files, unverifiable_count = evaluate_file_refs(refs, check_run)
        unverifiable_total += unverifiable_count
        if stale_files:
            stale_by_hit_index[hit_index] = stale_files
    stats_line = (
        f"turn-recall: file-refs candidates={len(hits)} with_refs={with_refs_count} "
        f"flagged={len(stale_by_hit_index)} unverifiable_refs={unverifiable_total} lookup={lookup_label}"
    )
    return stale_by_hit_index, stats_line
