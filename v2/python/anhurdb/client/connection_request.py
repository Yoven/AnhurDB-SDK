"""The single HTTP round trip, and the status-code to exception mapping.

Domain, in one sentence: send exactly ONE request and turn whatever came back
into either a parsed body or the right typed exception.

Junior Tip [why the mapping is the domain, 2026-09-05]: the public verbs above
(``get``/``post``/``patch``/``delete``) are grammar — they choose a method and a
path and nothing else. Everything that decides what an ANSWER MEANS lives here:
401/403 is ``AnhurAuthRefusedError`` (an ``AnhurAuthError`` with the server's
code), 409/415 are ``AnhurQueryError``, 429 is a retryable
``AnhurError``, a transport failure is ``AnhurConnectionError`` with the URL
stripped out (the URL carries the server address and would end up in logs). One
place to read when the question is "why did I get this exception?", split out of
a ``connection.py`` that had reached 593 lines against a ~300-line cut.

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

from .auth_errors import auth_error_from_response
from .connection_guards import QueryParams, read_capped_body
from .scope_errors import scope_error_from_response
from .session_limit import session_record_limit_from_response
from .connection_host import RequestExecutionHost
from .exceptions import (
    AnhurError,
    AnhurConnectionError,
    AnhurQueryError,
)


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
            AnhurQueryError: On 400/404/409/415/422.
            AnhurError: On 429, redirect (3xx), or 5xx.
            AnhurConnectionError: On network failure or timeout."""
        session = self._session
        if session is None:
            raise AnhurConnectionError(
                "Connection not established. Use 'async with Memory(...)' "
                "or call 'await client.connect()' first."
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

                # Map HTTP status codes to typed exceptions.
                # SECURITY: Error messages include status + server body but
                # never the API key or full URL (which could leak in logs).
                if response.status in (401, 403):
                    # Typed so the server's reason (l1_only, child_suspended,
                    # insufficient scope, ...) survives; still an AnhurAuthError.
                    raise auth_error_from_response(response.status, body_text)
                elif response.status in (400, 422):
                    # ADR-0048: acervo_read_only is typed; any other 400/422 is generic.
                    acervo_error = scope_error_from_response(response.status, body_text)
                    if acervo_error is not None:
                        raise acervo_error
                    raise AnhurQueryError(
                        f"Invalid request (HTTP {response.status}): {body_text[:500]}",
                        status_code=response.status,
                    )
                elif response.status == 404:
                    raise AnhurQueryError(
                        f"Resource not found (HTTP 404): {path}",
                        status_code=404,
                    )
                elif response.status == 409:
                    # A full session (ADR-0033) is typed; any other 409 is not.
                    limit_error = session_record_limit_from_response(409, body_text)
                    if limit_error is not None:
                        raise limit_error
                    # L2 library answers (collision, ambiguous upload id).
                    scope_error = scope_error_from_response(409, body_text)
                    if scope_error is not None:
                        raise scope_error
                    raise AnhurQueryError(
                        f"Conflict (HTTP 409): {body_text[:500]}",
                        status_code=409,
                    )
                elif response.status == 415:
                    raise AnhurQueryError(
                        f"Unsupported media type (HTTP 415): {body_text[:500]}",
                        status_code=415,
                    )
                elif response.status == 429:
                    raise AnhurError(
                        f"Rate limited (HTTP 429): {body_text[:200]}",
                        status_code=429,
                    )
                elif response.status in (301, 302, 303, 307, 308):
                    # Redirects are disabled for security. Log the attempt.
                    raise AnhurError(
                        f"Server returned redirect (HTTP {response.status}). "
                        f"Redirects are disabled to prevent credential leakage.",
                        status_code=response.status,
                    )
                elif response.status >= 500:
                    # A partial tenant-library delete carries every leg; it is
                    # decoded from the FULL body before the excerpt below.
                    scope_error = scope_error_from_response(response.status, body_text)
                    if scope_error is not None:
                        raise scope_error
                    raise AnhurError(
                        f"Server error (HTTP {response.status}): "
                        f"{body_text[:500]}",
                        status_code=response.status,
                    )
                elif response.status >= 400:
                    # Junior Tip [2026-11-27]: an unhandled 4xx (405, 408, 410, 413…)
                    # used to parse as a success body. Same rule as Go/TypeScript.
                    raise AnhurQueryError(
                        f"Request refused (HTTP {response.status}): {body_text[:500]}",
                        status_code=response.status,
                    )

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
