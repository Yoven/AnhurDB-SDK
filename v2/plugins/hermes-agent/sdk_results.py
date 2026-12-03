"""Plain-Python views of SDK results (the boundary with the ``anhurdb`` models).

One domain: turning the SDK's pydantic results into the small dicts and ints the
rest of the plugin works with, in ONE place. ``sdk_runtime`` was already past the
300-line house cut, so the hit normalisation (previously duplicated in ``_search``
and ``_search_by_type``) moved here when the staleness feature needed two more
fields from it.
"""

from __future__ import annotations

from typing import Any, Dict, Optional


def normalise_hit(hit: Any) -> Optional[Dict[str, Any]]:
    """One search hit as a plain dict, or ``None`` when it carries no record.

    ``related_ids`` and ``metadata`` are what the staleness check reads: a
    satellite's parent episodic is one of its related ids, and an episodic's refs
    live in its own metadata (a JSON string, exactly as the server stores it).
    """
    record = getattr(hit, "record", None)
    if record is None:
        return None
    return {
        "id": getattr(record, "id", 0),
        "type": getattr(record, "type", ""),
        "summary": getattr(record, "summary", ""),
        "similarity": getattr(hit, "similarity", 0.0),
        "session": getattr(record, "uuid", ""),
        "related_ids": list(getattr(record, "related_ids", None) or []),
        "metadata": getattr(record, "metadata", "") or "",
    }


def first_record_id(add_result: Any) -> Optional[int]:
    """Id of the first record a write created, or ``None`` when the server did not say.

    Junior Tip [the Python SDK answers differently from Go]: Go's ``AddResult.ID``
    is filled from ``records[0].ID`` on the ingest door. The Python ``AddResult.id``
    is ``None`` there (it only exists on the ``/records`` door), so reading it alone
    would silently disable every file reference. Take ``records[0].id`` first and
    fall back to ``id``; ``None``/0 mean "unknown", never "record zero".
    """
    for summary in getattr(add_result, "records", None) or []:
        record_id = getattr(summary, "id", 0)
        if isinstance(record_id, int) and record_id > 0:
            return record_id
        break
    fallback_id = getattr(add_result, "id", None)
    if isinstance(fallback_id, int) and fallback_id > 0:
        return fallback_id
    return None
