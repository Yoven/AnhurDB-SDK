"""Sessions — identity, registration and the per-session reads.

One domain: the write session every record belongs to. Generating a local id,
registering it on the server (``POST /api/v1/sessions``), resolving which
session a write goes to, and the reads keyed by one session (records list,
full-text history, clusters) or by all of them (aggregate stats).

Split out of ``client/__init__.py`` in 4.0.0 (house 300-line cut). The
container tag is NOT a session and lives in ``container_tag.py``.
"""

import secrets
from datetime import datetime, timezone
from typing import Any, Dict, List, Optional

from .connection import HTTPConnection
from .envelope import envelope_list
from .exceptions import AnhurQueryError
from .local_refusals import invalid_argument, require_path_value
from .session_stats import fetch_all_session_stats
from ..models import SessionStats


def _utc_timestamp() -> str:
    """Return current UTC time as ``YYYYMMDD-HHMMSS``."""
    now = datetime.now(timezone.utc)
    return now.strftime("%Y%m%d-%H%M%S")


class SessionMixin:
    """Session lifecycle and session-scoped reads."""

    _connection: HTTPConnection
    _container_tag: str
    _session_uuid: str
    _session_registered: bool

    def _generate_session_id(self) -> str:
        """Generate a local session id (does not register on the server).

        Format: ``<container_tag>-<YYYYMMDD-HHMMSS>-<6hex>``, byte-for-byte
        identical to Go ``NewSession`` and TS ``newSession``."""
        return (
            f"{self._container_tag}-{_utc_timestamp()}-{secrets.token_hex(3)}"
        )

    def _resolve_write_session_id(self, session_id: str = "") -> str:
        """Return the session id to attach to write payloads.

        Explicit ``session_id`` is passed through (server validates registration).
        Otherwise the client session must already be registered via
        ``create_session`` / ``open_session``.

        Junior Tip [sessionRegistered]: a local uuid is NOT enough to write.
        The container tag is never a session fallback either — substituting it
        would merge every conversation of this client into one session."""
        explicit_session_id = (session_id or "").strip()
        if explicit_session_id:
            return explicit_session_id
        if not self._session_registered or not self._session_uuid:
            # The 400 local refusal (S7 F03, 2026-12-13; was ValueError).
            raise invalid_argument(
                "add",
                "session_id is required — create a session first "
                "(POST /api/v1/sessions)",
            )
        return self._session_uuid

    async def create_session(
        self,
        metadata: Optional[Dict[str, Any]] = None,
        session_id: Optional[str] = None,
    ) -> str:
        """Register a write session with the server (required before writes).

        Posts ``POST /api/v1/sessions`` with optional ``session_id`` / ``metadata``.
        When ``session_id`` is omitted the server generates one (same as TypeScript
        ``createSession()``, Go ``CreateSession``, MCP ``create_session``).
        Sets ``self.session_id`` from the response.

        To register a caller-chosen id after ``new_session()``::

            await mem.create_session(session_id=mem.new_session())

        Or use ``open_session()`` (local generate + register in one call).

        Args:
            metadata:   Optional JSON object copied onto session records.
            session_id: Optional uuid to register (e.g. from ``new_session()``).

        Returns:
            The registered session id."""
        payload: Dict[str, Any] = {}
        if session_id:
            payload["session_id"] = session_id
        if metadata is not None:
            payload["metadata"] = metadata

        response_data = await self._connection.post(
            "/api/v1/sessions",
            payload,
        )
        registered_session_id = str(response_data.get("session_id", ""))
        if not registered_session_id:
            raise AnhurQueryError(
                "create_session: server returned empty session_id"
            )
        self._session_uuid = registered_session_id
        self._session_registered = True
        return registered_session_id

    async def open_session(
        self,
        metadata: Optional[Dict[str, Any]] = None,
    ) -> str:
        """Generate a fresh session id locally and register it on the server.

        Convenience wrapper around ``new_session()`` + ``create_session()``.

        Returns:
            The registered session id."""
        local_session_id = self._generate_session_id()
        return await self.create_session(
            metadata=metadata,
            session_id=local_session_id,
        )

    def new_session(self) -> str:
        """Generate a fresh local session id (does NOT register on the server).

        Prefer ``await create_session()`` or ``await open_session()`` before
        writes. To reuse this id, pass it to ``create_session(session_id=...)``:

        ``await mem.create_session(session_id=mem.new_session())``

        Returns:
            The new local session UUID."""
        self._session_uuid = self._generate_session_id()
        self._session_registered = False
        return self._session_uuid

    async def list_sessions(
        self,
    ) -> List[SessionStats]:
        """List ALL sessions with aggregate statistics, following pagination.

        The endpoint defaults to ``limit=50`` and reports the truncation in
        ``has_more``; this used to ignore it, so a 99-session tenant answered
        50 and looked complete. Loop and runaway brakes, with the WHY, live in
        ``session_stats.py``.

        Returns:
            One ``SessionStats`` per session — the tenant, never a single page.

            Junior Tip [the key is ``last_activity``, not ``last_active``]:
            the session row and the PROFILE stats block use two different
            spellings for the same idea, and both are correct on the wire
            (``database/list_sessions.go:38`` vs ``handler/profile.go:49``).
            TypeScript had this one wrong and read an always-undefined field."""
        rows = await fetch_all_session_stats(self._connection)
        return [SessionStats.model_validate(row) for row in rows]

    async def list_chat(
        self,
        session_uuid: str,
        *,
        consolidated: Optional[bool] = None,
        status: Optional[str] = None,
    ) -> List[Dict[str, Any]]:
        """List all records in a specific session (metadata only, no .gz body).

        Args:
            session_uuid: The session UUID.
            consolidated: Tri-state filter. ``None`` = all; ``True`` = only
                          consolidated; ``False`` = only non-consolidated.
            status:       Optional exact status filter (e.g. ``"saved"``).

        Returns:
            List of record dicts.

        Junior Tip [envelope only since 4.0.0]: the route always answers
        ``{"records", "count"}`` (``server/handler/record_session.go:184``);
        ``records`` is JSON ``null`` for an empty session (a nil Go slice), so
        ``or []`` is the current contract. The old ``data.get("records",
        data)`` that handed back a bare array or the whole envelope is gone."""
        session_segment = require_path_value("list_chat", "session_uuid", session_uuid)
        params: Dict[str, str] = {}
        if consolidated is not None:
            # Server parses (val == "true"); send the canonical lowercased form.
            params["consolidated"] = "true" if consolidated else "false"
        if status:
            params["status"] = status
        data = await self._connection.get(
            f"/api/v1/chats/{session_segment}",
            params=params or None,
        )
        return envelope_list(data, "/api/v1/chats/{uuid}", "records")

    async def get_session_history(
        self,
        session_uuid: str,
        limit: Optional[int] = None,
        offset: Optional[int] = None,
    ) -> Dict[str, Any]:
        """Get the full-text history of a session (the WHOLE session by default).

        Returns actual message content from the filesystem, unlike
        ``list_chat`` which returns metadata only.

        Args:
            session_uuid: The session UUID (escaped into the path; empty is
                          refused locally with a 400 ``AnhurQueryError``).
            limit:        Max records. ``None`` (default) omits it, and the REST
                          route then answers the ENTIRE session. An explicit
                          value is capped by the server at 1000.
            offset:       Rows to skip. ``None`` (default) omits it.

        Returns:
            Dict with ``records`` and ``count`` (the REST envelope; REST sends
            no total and no ``has_more``).

        Junior Tip [why the default stopped being 50, 2026-12-13 — S7 F08]: on
        REST an unset limit means the whole session
        (``service.ResolveSessionHistoryWindow``), and the answer carries no
        total and no ``has_more`` to page on. A default of 50 cut every longer
        session with HTTP 200 and nothing to tell the caller it was cut. Go
        (``GetSessionHistory(ctx, uuid, 0, 0)``) and TypeScript (omitted
        options) both read the whole session; Python now does too."""
        session_segment = require_path_value("get_session_history", "session_uuid", session_uuid)
        params: Dict[str, str] = {}
        if limit is not None:
            params["limit"] = str(limit)
        if offset is not None:
            params["offset"] = str(offset)
        return await self._connection.get(
            f"/api/v1/sessions/{session_segment}/history",
            params=params or None,
        )

    async def get_session_clusters(
        self,
        session_uuid: str,
    ) -> Dict[str, Any]:
        """Get mathematically clustered topological groups for a session.

        Uses vector similarity and clustering to identify thematic groups
        within the session's records.

        Args:
            session_uuid: The session UUID.

        Returns:
            Dict with cluster assignments."""
        session_segment = require_path_value("get_session_clusters", "session_uuid", session_uuid)
        return await self._connection.get(
            f"/api/v1/sessions/{session_segment}/clusters",
        )


__all__ = ["SessionMixin"]
