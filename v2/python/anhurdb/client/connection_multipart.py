"""Multipart file upload over ``multipart/form-data``.

Domain, in one sentence: put ONE file plus its form fields on the wire and read
the answer back — the only request shape in this SDK that is not a JSON body.

Junior Tip [why upload is not just another verb, 2026-09-05]: every other
method here hands aiohttp a ``json=`` kwarg and lets it own the encoding. This
one builds ``FormData`` and must let aiohttp own the MIME BOUNDARY, which means
it must NOT inherit a session-level ``Content-Type: application/json`` — a
sticky JSON content type made uploads arrive as JSON and AnhurDB answered
HTTP 400 "failed to parse multipart form". That constraint belongs to this
domain alone, so the code and the constraint now live in one file, split out of
a ``connection.py`` that had reached 593 lines against a ~300-line cut.
"""

import aiohttp
import asyncio
import json
from typing import Any, Dict, Optional

from ..version import USER_AGENT
from .connection_guards import read_capped_body
from .connection_host import MultipartUploadHost
from .exceptions import (
    AnhurError,
    AnhurConnectionError,
)
from .local_refusals import invalid_argument
from .response_errors import error_from_response


class MultipartUploadMixin:
    """``POST`` of a single file as ``multipart/form-data``. Mixed into
    ``HTTPConnection``.

    It is a mixin rather than a free function because an upload is a use of an
    OPEN connection, not a standalone act: it needs the live session and the
    credentials the host owns. ``MultipartUploadHost``
    (``connection_host.py``) is the declared list of exactly what it reads —
    ``base_url``, ``api_key``, ``tenant_id``, ``_session`` and
    ``_max_response_size`` — and typing ``self`` with it is what keeps that list
    honest on both sides.
    """

    async def post_multipart(
        self: MultipartUploadHost,
        path: str,
        file_field: str,
        file_data: bytes,
        filename: str,
        extra_fields: Optional[Dict[str, str]] = None,
    ) -> Any:
        """Send a POST request with multipart/form-data (file upload).

        Args:
            path:         API path.
            file_field:   Form field name for the file.
            file_data:    Raw file bytes.
            filename:     Original filename (used for MIME detection).
            extra_fields: Additional string form fields.

        Returns:
            Parsed JSON response body."""
        session = self._session
        if session is None:
            # A usage error, never a retryable transport failure (S7 F03).
            raise invalid_argument(
                "upload",
                "connection not established; use 'async with Memory(...)' "
                "or call 'await client.connect()' first",
            )

        form = aiohttp.FormData()
        form.add_field(file_field, file_data, filename=filename)
        if extra_fields:
            for key, value in extra_fields.items():
                form.add_field(key, value)

        # Auth only — FormData sets multipart/form-data + boundary.
        # Session must NOT carry a default Content-Type (see __init__).
        headers: Dict[str, str] = {
            "X-API-Key": self.api_key,
            "User-Agent": USER_AGENT,
        }
        if self.tenant_id:
            headers["X-Tenant-ID"] = self.tenant_id

        url = f"{self.base_url}{path}"
        try:
            async with session.post(
                url,
                data=form,
                headers=headers,
                allow_redirects=False,
            ) as response:
                raw = await read_capped_body(response, self._max_response_size)
                body_text = raw.decode("utf-8", errors="replace")

                # Same classifier as the JSON path (``response_errors.py``): a
                # second copy of the status ladder had already drifted once.
                status_error = error_from_response(response.status, body_text, path)
                if status_error is not None:
                    raise status_error

                if not body_text:
                    return {}
                try:
                    return json.loads(body_text)
                except json.JSONDecodeError:
                    return {"message": body_text[:1000]}

        except asyncio.TimeoutError as exc:
            # Junior Tip [MUST come before ClientError]: asyncio.TimeoutError is not
            # an aiohttp.ClientError, so an upload timeout escaped raw with an empty
            # message (SDK_ERROR_CONTRACT defect nº1, the JSON path was fixed on
            # 2026-08-13 but this path was not). The server may still have stored it.
            raise AnhurConnectionError(
                "upload timed out (the server may still have processed it)",
                kind=AnhurError.KIND_TIMEOUT,
            ) from exc
        except aiohttp.ClientError as exc:
            raise AnhurConnectionError(
                f"Failed to connect to AnhurDB: {type(exc).__name__}",
                kind=AnhurError.KIND_TRANSPORT,
            ) from exc

    # -- Internal request engine --------------------------------------------
