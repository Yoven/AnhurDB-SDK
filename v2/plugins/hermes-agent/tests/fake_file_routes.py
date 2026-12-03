"""Extra routes of the fake AnhurDB server, for the file-reference tests.

One domain: the three routes the file-reference feature needs that the base fake in
``conftest.py`` does not serve — ``PATCH /api/v1/records/{id}``, multipart
``POST /api/v1/upload`` and ``POST /api/v1/query`` — plus the state they record.
It is a separate module because ``conftest.py`` would otherwise pass the ~300-line
cut. ``conftest.py`` calls ``install_file_routes_state`` once per fake server and
delegates unknown POST/PATCH paths to the handlers below.

The shapes mirror the real server as the SDK sees it: upload answers HTTP 202 with
``{"record_id": n, "status": "processing", "message": ...}``; PATCH carries the
metadata as a JSON-ENCODED STRING (``record_by_id.update`` encodes a dict that way);
query answers ``{"records": [...]}``.
"""

from __future__ import annotations

import email
import json
import re
import time
from typing import Any, Dict, List

_PATCH_PATH_PATTERN = re.compile(r"^/api/v1/records/(\d+)$")


def install_file_routes_state(state: Any) -> None:
    """Attach the recording fields to a ``FakeAnhurDBState`` (idempotent)."""
    state.uploads = []  # [{"filename", "content", "fields": {...}}]
    state.patches = []  # [{"record_id", "metadata": {...parsed...}}]
    state.query_asts = []  # every AST the query route received
    state.stored_records = []  # records the query route may answer (dicts)
    state.next_upload_record_id = 900
    state.upload_response_without_record_id = False
    state.upload_delay_seconds = 0.0
    state.query_delay_seconds = 0.0
    state.failing_patch = False


def parse_multipart(content_type: str, raw_body: bytes) -> Dict[str, Any]:
    """Parse one multipart/form-data body into ``{"filename", "content", "fields"}``."""
    parsed_message = email.message_from_bytes(
        b"Content-Type: " + content_type.encode("latin-1") + b"\r\n\r\n" + raw_body
    )
    upload: Dict[str, Any] = {"filename": "", "content": b"", "fields": {}}
    for part in parsed_message.get_payload():
        field_name = part.get_param("name", header="content-disposition")
        part_bytes = part.get_payload(decode=True) or b""
        if part.get_filename() is not None:
            upload["filename"] = part.get_filename()
            upload["content"] = part_bytes
        else:
            upload["fields"][field_name] = part_bytes.decode("utf-8")
    return upload


def handle_extra_post(handler: Any, state: Any, path: str, json_body: Dict[str, Any]) -> bool:
    """Serve upload and query; return True when the route was handled."""
    if path == "/api/v1/upload":
        upload = parse_multipart(handler.headers.get("Content-Type", ""), handler.raw_body)
        state.uploads.append(upload)
        if state.upload_delay_seconds:
            time.sleep(state.upload_delay_seconds)
        state.next_upload_record_id += 1
        payload: Dict[str, Any] = {
            "message": "accepted",
            "status": "processing",
            "filename": upload["filename"],
        }
        if not state.upload_response_without_record_id:
            payload["record_id"] = state.next_upload_record_id
        handler._respond(202, payload)
        return True
    if path == "/api/v1/query":
        state.query_asts.append(json_body)
        if state.query_delay_seconds:
            time.sleep(state.query_delay_seconds)
        filters = json_body.get("filters", {})
        wanted_ids = set(filters.get("id", {}).get("$in", []))
        wanted_type = filters.get("type", {}).get("$eq")
        matching: List[Dict[str, Any]] = [
            record
            for record in state.stored_records
            if record["id"] in wanted_ids and (wanted_type is None or record.get("type") == wanted_type)
        ]
        handler._respond(200, {"records": matching or None})
        return True
    return False


def handle_patch(handler: Any, state: Any, path: str, json_body: Dict[str, Any]) -> None:
    """Serve ``PATCH /api/v1/records/{id}`` (the merge patch of ``metadata.file_refs``)."""
    state.request_log.append(f"PATCH {path}")
    if state.failing_patch or path in state.failing_paths:
        handler._respond(500, {"error": "injected failure"})
        return
    path_match = _PATCH_PATH_PATTERN.match(path)
    if path_match is None:
        handler._respond(404, {"error": f"no fake route for {path}"})
        return
    raw_metadata = json_body.get("metadata", "{}")
    state.patches.append({"record_id": int(path_match.group(1)), "metadata": json.loads(raw_metadata)})
    handler._respond(200, {"message": "updated"})
