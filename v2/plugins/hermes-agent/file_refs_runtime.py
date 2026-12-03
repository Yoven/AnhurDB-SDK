"""The three SDK calls the file-reference feature adds, on top of ``AnhurRuntime``.

One domain: upload an attachment, merge-patch a record's metadata, and look up the
episodic records among some ids. ``sdk_runtime.py`` is already past the 300-line
house cut and must not grow, so these calls live here and borrow the runtime's
event loop and client through ``_run`` / ``_ensure_client`` (same package, same
owner: this module is a friend of ``AnhurRuntime``, not a second client).

Every method blocks up to an explicit timeout and raises ``AnhurRuntimeError`` on
any failure, exactly like the runtime's own methods, so ``deliver_with_retry`` and
the fail-open callers treat them the same way.
"""

from __future__ import annotations

from typing import Any, Dict, List, Sequence

from .file_refs import FILE_REFS_METADATA_KEY, FileRef
from .sdk_runtime import AnhurRuntime, AnhurRuntimeError


class FileRefsGateway:
    """Blocking facade for upload / metadata patch / episodic lookup."""

    def __init__(self, runtime: AnhurRuntime) -> None:
        self._runtime = runtime

    @property
    def default_timeout_seconds(self) -> float:
        """Same caller-side deadline the runtime gives its writes (HTTP timeout + 5 s)."""
        return float(self._runtime._config.http_timeout_seconds) + 5.0

    def upload_document(
        self,
        file_name: str,
        content: bytes,
        session_id: str,
        linked_episodic_id: int,
        timeout_seconds: float,
    ) -> int:
        """Upload ``content`` as a chat attachment of an episodic; return its root record id.

        ``mode="chat"`` hangs the file as a sub-tree of ``linked_episodic_id`` in
        ``session_id`` (the SDK sends the ``mode``, ``session_id`` and
        ``linked_episodic_id`` form fields). Returns 0 when the server accepted the
        upload but sent no record id; the caller treats that as a failure.
        """

        async def upload() -> int:
            client = await self._runtime._ensure_client()
            upload_result = await client.upload_file(
                file_name,
                content,
                session_id=session_id,
                linked_episodic_id=linked_episodic_id,
                mode="chat",
            )
            return int(getattr(upload_result, "record_id", 0) or 0)

        return int(self._runtime._run(upload, timeout_seconds))

    def patch_file_refs(self, record_id: int, refs: Sequence[FileRef], timeout_seconds: float) -> None:
        """Merge-patch ``metadata.file_refs`` onto a record (RFC 7396, ADR-0035).

        Junior Tip [merge patch, so only OUR key travels]: keys not sent are
        untouched and arrays are replaced whole. Sending only ``file_refs`` cannot
        clobber what the extraction agents write into the same column — no
        read-modify-write, no lost update.
        """
        wire_refs = [ref.to_wire() for ref in refs]

        async def patch() -> None:
            client = await self._runtime._ensure_client()
            await client.update(record_id, metadata={FILE_REFS_METADATA_KEY: wire_refs})

        self._runtime._run(patch, timeout_seconds)

    def fetch_episodics(self, record_ids: Sequence[int], timeout_seconds: float) -> List[Dict[str, Any]]:
        """ONE query for the episodic records among ``record_ids``.

        Returns ``[{"id", "uuid", "metadata"}]``. The limit is explicit because the
        server's default page is 50 and the builder defaults to 50 too.
        """
        if not record_ids:
            return []

        async def query() -> List[Dict[str, Any]]:
            from anhurdb.query import QueryBuilder  # noqa: PLC0415 (lazy, like the client import)

            client = await self._runtime._ensure_client()
            query_builder = QueryBuilder().where(id__in=list(record_ids), type="episodic").limit(len(record_ids))
            records = await client.query(query_builder)
            return [
                {
                    "id": getattr(record, "id", 0),
                    "uuid": getattr(record, "uuid", ""),
                    "metadata": getattr(record, "metadata", "") or "",
                }
                for record in records
            ]

        fetched = self._runtime._run(query, timeout_seconds)
        if not isinstance(fetched, list):
            raise AnhurRuntimeError("episodic lookup returned an unexpected result")
        return fetched
