"""``download_export`` mechanics: stream a finished export to disk and resume
a partial file with HTTP Range.

One domain: ONE ``GET .../download`` attempt written to ``<destination>.partial``.
The orchestration (retry once after a 416, the final rename) lives in
``client_key_export.py``. Parity: Go ``client_key_export_download.go``,
TypeScript ``clientKeyExportDownload.ts``.

Junior Tip [why not ``_send``]: ``_send`` reads the whole body into memory and
parses JSON; a package is gigabytes of binary. This path streams chunk by chunk
(1 MiB) and never holds more than one chunk.
"""

import asyncio
import os
import re
from typing import Optional, Tuple

import aiohttp

from .client_key_errors import AnhurClientAPIError, parse_retry_after, unexpected_response
from .exceptions import AnhurConnectionError, AnhurError

_CHUNK_BYTES = 1 << 20
_ERROR_BODY_LIMIT = 64 * 1024
_CONTENT_RANGE = re.compile(r"^bytes (?:(\d+)-\d+|\*)/(\d+|\*)$")


def partial_file_size(partial_path: str) -> int:
    """Size of the partial file, 0 when it does not exist."""
    return os.path.getsize(partial_path) if os.path.isfile(partial_path) else 0


def parse_content_range(header_value: Optional[str]) -> Optional[Tuple[int, int]]:
    """Read ``bytes START-END/TOTAL`` and ``bytes */TOTAL``.

    Returns ``(start, total)``; ``start`` is -1 for the ``*`` form and ``total``
    is -1 when the server wrote ``*``. None when the header is malformed."""
    match = _CONTENT_RANGE.match((header_value or "").strip())
    if match is None:
        return None
    start = int(match.group(1)) if match.group(1) is not None else -1
    total = int(match.group(2)) if match.group(2) != "*" else -1
    return start, total


async def download_attempt(
    session: aiohttp.ClientSession, url: str, path: str, partial_path: str, offset: int, read_timeout: float
) -> Tuple[Optional[Tuple[int, int]], bool]:
    """Perform ONE GET. Returns ``((final_size, resumed_from), restart)``;
    ``restart`` True means "the partial file is useless, delete it and ask
    again from zero" (and the first element is None).

    Junior Tip [timeout is per read, not total]: the session's 30 s total
    timeout would cut any package that takes longer than that to download. The
    request overrides it with ``total=None`` and a ``sock_read`` idle limit, so
    a stalled server still fails but a long healthy transfer does not."""
    headers = {"Accept-Encoding": "identity"}  # a decompressed body would break byte offsets
    if offset > 0:
        headers["Range"] = f"bytes={offset}-"
    timeout = aiohttp.ClientTimeout(total=None, sock_connect=read_timeout, sock_read=read_timeout)
    try:
        async with session.get(url, headers=headers, allow_redirects=False, timeout=timeout) as response:
            status = response.status
            if status == 200:
                return await _write_body(response, path, partial_path, 0, response.content_length), False
            if status == 206:
                parsed = parse_content_range(response.headers.get("Content-Range"))
                if parsed is None or parsed[0] != offset or offset == 0:
                    raise unexpected_response("GET", path, "206 answer does not continue the requested offset")
                return await _write_body(response, path, partial_path, offset, parsed[1] if parsed[1] >= 0 else None), False
            if status == 416:
                parsed = parse_content_range(response.headers.get("Content-Range"))
                if offset > 0 and parsed is not None and parsed[1] == offset:
                    return (offset, offset), False
                if offset > 0:
                    return None, True
            raw = await response.content.read(_ERROR_BODY_LIMIT)
            raise AnhurClientAPIError.from_body(
                status, "GET", path, raw.decode("utf-8", errors="replace"),
                retry_after=parse_retry_after(response.headers.get("Retry-After")),
            )
    except asyncio.TimeoutError as exc:
        raise AnhurConnectionError(
            "request timed out (the server may still have processed it)", kind=AnhurError.KIND_TIMEOUT
        ) from exc
    except aiohttp.ClientError as exc:
        # SECURITY: never quote the URL (server address ends up in logs).
        raise AnhurConnectionError(
            f"Failed to connect to AnhurDB: {type(exc).__name__}", kind=AnhurError.KIND_TRANSPORT
        ) from exc


async def _write_body(
    response: aiohttp.ClientResponse, path: str, partial_path: str, offset: int, expected_total: Optional[int]
) -> Tuple[int, int]:
    """Copy the body to the partial file (appending when ``offset`` > 0) and
    check the final size against ``expected_total`` (None = unknown)."""
    flags = os.O_WRONLY | os.O_CREAT | (os.O_APPEND if offset > 0 else os.O_TRUNC)
    written = 0
    # The partial file stays on disk if the transfer breaks: it is the resume point.
    with os.fdopen(os.open(partial_path, flags, 0o600), "ab" if offset > 0 else "wb") as partial_file:
        async for chunk in response.content.iter_chunked(_CHUNK_BYTES):
            await asyncio.to_thread(partial_file.write, chunk)
            written += len(chunk)
        await asyncio.to_thread(partial_file.flush)
        await asyncio.to_thread(os.fsync, partial_file.fileno())
    final_size = offset + written
    if expected_total is not None and expected_total >= 0 and final_size != expected_total:
        raise unexpected_response(
            "GET", path,
            f"download ended at {final_size} of {expected_total} bytes; call download_export again to resume",
        )
    return final_size, offset
