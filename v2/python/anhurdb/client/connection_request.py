"""The single HTTP round trip, and the status-code to exception mapping.

Domain, in one sentence: send exactly ONE request and turn whatever came back
into either a parsed body or the right typed exception.

Junior Tip [why the mapping is the domain, 2026-09-05]: the public verbs above
(``get``/``post``/``patch``/``delete``) are grammar — they choose a method and a
path and nothing else. Everything that decides what an ANSWER MEANS lives here:
401/403 is ``AnhurAuthRefusedError`` (an ``AnhurAuthError`` with the server's
code), 409/415 are ``AnhurQueryError``, 429 is a retryable
``AnhurError``, a transport failure is ``AnhurConnectionError`` with the URL
stripped out (the URL carries the server address and would end up in logs). Split out
of a ``connection.py`` that had reached 593 lines against a ~300-line cut.
Since 2026-12-13 the status ladder itself lives in ``response_errors.py``,
shared with the multipart upload; this file keeps the round trip and the two
no-answer outcomes (timeout, transport failure).

Junior Tip [there is NO retry loop here, and that is deliberate]: the transport
issues one request and surfaces the outcome verbatim. A retry hidden in the
transport turns a non-idempotent call (ingest, create) into a duplicate the
caller never asked for and cannot see. Retrying is the caller's decision, which
is exactly why every error above carries a ``Retryable`` classification.
"""

import asyncio
import aiohttp
import json
from typing import Any, Optional
from urllib.parse import urlencode

from .connection_guards import QueryParams, read_capped_body
from .connection_host import RequestExecutionHost
from .exceptions import (
    AnhurError,
    AnhurConnectionError,
)
from .local_refusals import invalid_argument
from .response_errors import error_from_response


class RequestExecutionMixin:
    """One request, one answer, one typed outcome. Mixed into
    ``HTTPConnection``.

    The state it works on belongs to the host, and ``RequestExecutionHost``
    (``connection_host.py``) is the declared list of what it reads:
    ``base_url``, ``_session``, ``_before_request`` and ``_max_response_size``.
    Typing ``self`` with that protocol is what makes mypy check the two
    directions that matter — this body against the contract, and
    ``HTTPConnection`` against the same contract — instead of taking either
    side's word for it.
    """

    async def _request(
        self: RequestExecutionHost,
        method: str,
        path: str,
        body: Any = None,
        params: Optional[QueryParams] = None,
        raw_text: bool = False,
        raw_bytes: bool = False,
    ) -> Any:
        """Execute a single HTTP request and return parsed JSON.

        Issues exactly one request and surfaces the result — success, typed HTTP
        error, or connection failure — with no client-side retry.

        Security:
          - Response body capped at ``max_response_size`` to prevent OOM.
          - Error messages never include the API key.
          - Redirects are disabled (header leak protection).

        Args:
            raw_text:  When True, a non-JSON 2xx body is returned as the decoded
                       string rather than wrapped in ``{"message": ...}``.
            raw_bytes: When True, a 2xx answer is returned as the tuple
                       ``(body_bytes, content_type)`` with no decoding at all (binary
                       payloads such as an acervo page image). Errors map as usual.

        Raises:
            AnhurAuthRefusedError: On 401/403 (an ``AnhurAuthError`` carrying
                the server's ``code``/``detail``).
            AnhurQueryError: On 400/404/409/415/422 and any other 4xx; also
                (status 400, nothing sent) when the connection is not open.
            AnhurContentIntegrityError: On a 500 ``content_integrity``
                (kind server, NOT retryable).
            AnhurError: On 429, redirect (3xx), or any other 5xx.
            AnhurConnectionError: On network failure or timeout, including a
                body that stalls or resets after the headers arrived.

        ``asyncio.CancelledError`` (the caller cancelled the task) is never
        caught here: it propagates untouched, so cancellation is never
        reported as a timeout or a transport failure."""
        session = self._session
        if session is None:
            # Junior Tip [a usage error, not a transport failure — S7 F03,
            # 2026-12-13]: this used to be AnhurConnectionError (kind
            # transport, retryable=True), so a retry loop repeated a call that
            # can never succeed and the README's "Server unreachable" branch
            # fired for a programming error. Nothing was sent: it is the 400
            # local refusal of the error contract.
            raise invalid_argument(
                "request",
                "connection not established; use 'async with Memory(...)' "
                "or call 'await client.connect()' first",
            )
        if self._before_request is not None:
            await self._before_request()
            session = self._session
            if session is None:
                raise AnhurConnectionError("Connection closed during token refresh")

        # Build URL with optional query string.
        url = f"{self.base_url}{path}"
        if params:
            url += "?" + urlencode(params)

        try:
            async with session.request(
                method,
                url,
                json=body,
                allow_redirects=False,
            ) as response:
                # SECURITY: cap preservado DENTRO de _read_capped_body — que lê
                # até EOF em loop (o read(n) único truncava; ver a Junior Tip
                # do helper e o incidente de busca vazia de 2026-07-30).
                raw = await read_capped_body(response, self._max_response_size)
                body_text = raw.decode("utf-8", errors="replace")

                # Map the status to the typed exception (``response_errors.py``).
                # SECURITY: messages include status + server body but never the
                # API key or full URL (which could leak in logs).
                status_error = error_from_response(response.status, body_text, path)
                if status_error is not None:
                    raise status_error

                if raw_bytes:
                    return raw, response.headers.get("Content-Type", "")

                if not body_text:
                    return {}

                try:
                    return json.loads(body_text)
                except json.JSONDecodeError:
                    # Plain-text body. ``read_content`` wants it verbatim;
                    # everyone else gets the SDK's ``{"message": ...}``
                    # envelope for a non-JSON success body.
                    if raw_text:
                        return body_text
                    return {"message": body_text[:1000]}

        except asyncio.TimeoutError as exc:
            # Junior Tip [MUST come before ClientError, 2026-08-13]:
            # asyncio.TimeoutError is NOT a subclass of aiohttp.ClientError, so
            # aiohttp's total-timeout escaped this handler entirely and reached
            # callers raw — with str(exc) == '' and no status. A benchmark run
            # aborted on exactly that empty error. On a write, a timeout means
            # the server may or may not have committed; the SDK never retries
            # writes for you.
            raise AnhurConnectionError(
                "request timed out (the server may still have processed it)",
                kind=AnhurError.KIND_TIMEOUT,
            ) from exc
        except aiohttp.ClientError as exc:
            # SECURITY: Do not include the full URL in error messages
            # as it could be logged and contains the server address.
            raise AnhurConnectionError(
                f"Failed to connect to AnhurDB: {type(exc).__name__}",
                kind=AnhurError.KIND_TRANSPORT,
            ) from exc
