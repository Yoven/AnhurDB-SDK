"""Client export on ``ClientAPI``: create, status, download (Range resume), wait.

One domain: the four ``/api/v1/client/export*`` operations (client key, scope
``admin``). Streaming mechanics live in ``client_key_export_download.py``,
shapes in ``client_key_export_types.py``. Parity: Go ``client_key_export.go``,
TypeScript ``clientKeyExport.ts``.
"""

import asyncio
import os
import time
from datetime import datetime
from typing import Any, Dict, Optional
from urllib.parse import quote

from .client_key_errors import (
    AnhurClientAPIError,
    invalid_param,
    missing_field,
    unexpected_response,
)
from .client_key_export_download import download_attempt, partial_file_size
from .client_key_export_types import ExportDownload, ExportJobStatus, ExportRequest
from .client_key_transport import ClientKeyTransport
from .exceptions import AnhurConnectionError, AnhurExportWaitTimeout

_EXPORT_PATH = "/api/v1/client/export"
_PARTIAL_SUFFIX = ".partial"
_WAIT_DEFAULT_INTERVAL = 5.0
_WAIT_DEFAULT_TIMEOUT = 1800.0


def _require_job_id(job_id: str) -> str:
    """Refuse an empty job id and escape the rest for the URL path."""
    if not (job_id or "").strip():
        raise invalid_param("job_id is required")
    return quote(job_id, safe="")


def _parse_time(answer: Dict[str, Any], field_name: str, path: str) -> Optional[datetime]:
    """Read an optional RFC 3339 timestamp (absent or "" is None)."""
    text = answer.get(field_name)
    if text in (None, ""):
        return None
    try:
        return datetime.fromisoformat(str(text).replace("Z", "+00:00"))
    except ValueError:
        raise unexpected_response("GET", path, "a timestamp is not RFC 3339") from None


def _redact(error: AnhurClientAPIError, secret: str) -> AnhurClientAPIError:
    """A copy of a server refusal with ``secret`` removed from every text field.

    Junior Tip [defence in depth]: AnhurDB never echoes ``edge_key`` today. The
    guarantee "the key is in no exception text" must not depend on that staying
    true. The message is built in ``__init__``, so the exception is rebuilt."""
    def clean(text: str) -> str:
        return text.replace(secret, "[redacted]")

    return AnhurClientAPIError(
        error.status_code or 0, error.method, error.path,
        code=clean(error.code), detail=clean(error.detail), error_type=error.error_type,
        body=clean(error.body), retry_after=error.retry_after,
    )


class ClientKeyExport(ClientKeyTransport):
    """The export operations; ``ClientAPI`` inherits them."""

    async def create_export(self, request: ExportRequest) -> str:
        """Start an export job and return its job id (HTTP 202).

        Refusals are ``AnhurClientAPIError`` with ``code``: 400
        ``recipient_required`` / ``invalid_recipient`` / ``invalid_edge_key`` /
        ``edge_key_exclusive``, 403 ``admin_scope_required``, 404
        ``tenant_not_found``, 409 ``export_in_progress``, 503 ``export_busy``
        (``retry_after`` is the server's Retry-After), 507
        ``insufficient_storage``.

        Junior Tip [no retry, and why a 409 is not swallowed]: starting a job is
        not idempotent. A 409 means this client already has an active job;
        retrying would only be refused again, so the SDK reports it and the
        caller decides whether to poll the active job."""
        request.validate()
        refusal: Optional[AnhurClientAPIError] = None
        try:
            answer = await self._send("POST", _EXPORT_PATH, request.to_wire())
        except AnhurClientAPIError as error:
            if not request.edge_key:
                raise
            refusal = _redact(error, request.edge_key)
        if refusal is not None:
            # Raised OUTSIDE the except block on purpose: inside it, Python would
            # chain the original exception (text with the echoed key) as __context__.
            raise refusal
        job_id = answer.get("job_id")
        if not isinstance(job_id, str) or not job_id:
            raise unexpected_response("POST", _EXPORT_PATH, missing_field("job_id"))
        return job_id

    async def export_status(self, job_id: str) -> ExportJobStatus:
        """Read one job. 404 ``job_not_found`` covers an unknown id AND a job of
        another client; 410 ``export_expired`` is the owner after the 72 hours."""
        path = f"{_EXPORT_PATH}/{_require_job_id(job_id)}"
        answer = await self._send("GET", path)
        if not answer.get("job_id") or not answer.get("status"):
            raise unexpected_response("GET", path, missing_field("status"))
        size_bytes = answer.get("size_bytes")
        return ExportJobStatus(
            job_id=str(answer["job_id"]),
            status=str(answer["status"]),
            scope=str(answer.get("scope") or ""),
            format=str(answer.get("format") or ""),
            plaintext=answer.get("plaintext") is True,
            created_at=_parse_time(answer, "created_at", path),
            size_bytes=size_bytes if isinstance(size_bytes, int) and not isinstance(size_bytes, bool) else 0,
            manifest_sha256=str(answer.get("manifest_sha256") or ""),
            expires_at=_parse_time(answer, "expires_at", path),
            download_url=str(answer.get("download_url") or ""),
            error=str(answer.get("error") or ""),
        )

    async def wait_for_export(
        self, job_id: str, interval: float = _WAIT_DEFAULT_INTERVAL, timeout: float = _WAIT_DEFAULT_TIMEOUT
    ) -> ExportJobStatus:
        """Poll ``export_status`` until the job is terminal and return that status.

        A ``failed`` or ``expired`` job is RETURNED, not raised: its ``error``
        text is data the caller must read. Only a server refusal or
        ``AnhurExportWaitTimeout`` raises.

        Junior Tip [why the sleep is clamped to the time left]: sleeping a full
        ``interval`` past the deadline would overshoot ``timeout`` by up to
        ``interval``."""
        interval = interval if interval > 0 else _WAIT_DEFAULT_INTERVAL
        timeout = timeout if timeout > 0 else _WAIT_DEFAULT_TIMEOUT
        deadline = time.monotonic() + timeout
        while True:
            status = await self.export_status(job_id)
            if status.is_terminal:
                return status
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise AnhurExportWaitTimeout(f"export wait timed out: job {job_id} still {status.status} after {timeout:g}s")
            await asyncio.sleep(min(interval, remaining))

    async def download_export(self, job_id: str, destination: str) -> ExportDownload:
        """Stream a finished export to ``destination`` without loading it in memory.

        Bytes go to ``destination + ".partial"`` and the file is renamed only
        when the size matches what the server announced, so a reader of
        ``destination`` never sees a truncated package. If the partial file
        exists the request carries ``Range: bytes=N-`` and a 206 appends; a 200
        (Range ignored) rewrites it; a 416 promotes a complete partial file or
        discards a stale one and restarts once. After an interrupted transfer call
        again with the same arguments.

        Junior Tip [the package is not verified here]: ``manifest_sha256`` is the
        hash of MANIFEST.json INSIDE the package, not of the downloaded bytes.
        Compare it after decrypting and unpacking, against ``export_status``."""
        path = f"{_EXPORT_PATH}/{_require_job_id(job_id)}/download"
        if not (destination or "").strip():
            raise invalid_param("destination path is required")
        session = self._session
        if session is None:
            raise AnhurConnectionError(
                "Connection not established. Use 'async with ClientAPI(...)' "
                "or call 'await api.connect()' first."
            )
        partial_path = destination + _PARTIAL_SUFFIX
        read_timeout = self._timeout.total or 30.0
        for _ in range(2):
            offset = partial_file_size(partial_path)
            outcome, restart = await download_attempt(
                session, self.base_url + path, path, partial_path, offset, read_timeout
            )
            if restart:
                if os.path.exists(partial_path):
                    os.remove(partial_path)
                continue
            assert outcome is not None
            os.replace(partial_path, destination)
            return ExportDownload(path=destination, bytes=outcome[0], resumed_from=outcome[1])
        raise unexpected_response("GET", path, "server kept answering 416 for a fresh download")


__all__ = ["ClientKeyExport"]
