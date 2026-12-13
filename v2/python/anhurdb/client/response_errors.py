"""Which typed exception a NON-2xx data-plane answer becomes.

Domain, in one sentence: given the status, the FULL body and the request path of
an answer that came back, return the exception the caller must see (or ``None``
when the answer is a success the caller should parse).

Junior Tip [why ONE function for both request shapes, 2026-12-13]: the JSON
round trip (``connection_request.py``) and the multipart upload
(``connection_multipart.py``) used to carry two copies of this status ladder.
They had already drifted once (the upload path never typed a 5xx body), and the
S7 sweep had to add the ``content_integrity`` exception to both. Two copies of a
classification rule are two places a fix can miss; the cross-SDK parity test
(``tests/test_error_contract_parity.py``) feeds the shared fixture through this
one function and through both live paths, so a divergence fails a test instead
of reaching a caller.
"""

from typing import Optional

from .auth_errors import auth_error_from_response, decode_error_envelope
from .exceptions import AnhurContentIntegrityError, AnhurError, AnhurQueryError
from .scope_errors import scope_error_from_response
from .session_limit import session_record_limit_from_response

#: The redirect statuses the transport refuses to follow (credential leak guard).
REDIRECT_STATUSES = frozenset({301, 302, 303, 307, 308})


def error_from_response(status: int, body_text: str, path: str) -> Optional[AnhurError]:
    """Classify one answer. ``None`` means "not an error, parse the body".

    Args:
        status:    The HTTP status the server answered.
        body_text: The FULL decoded body (typed decoders need more than the
                   500-character excerpt used in messages).
        path:      The request path, used only in the 404 and integrity
                   messages; any query string is stripped so a filter value
                   never lands in a log line.

    Returns:
        The exception to raise, or ``None`` for a status the caller treats as
        success (2xx and the 1xx/3xx statuses that are not refused redirects).
    """
    if status in (401, 403):
        # Typed so the server's reason (l1_only, child_suspended, ...) survives.
        return auth_error_from_response(status, body_text)
    if status in (400, 422):
        # ADR-0048: acervo_read_only is typed; any other 400/422 is generic.
        typed_error = scope_error_from_response(status, body_text)
        if typed_error is not None:
            return typed_error
        return AnhurQueryError(
            f"Invalid request (HTTP {status}): {body_text[:500]}", status_code=status
        )
    if status == 404:
        return AnhurQueryError(
            f"Resource not found (HTTP 404): {_path_without_query(path)}", status_code=404
        )
    if status == 409:
        return _conflict_error(body_text)
    if status == 415:
        return AnhurQueryError(
            f"Unsupported media type (HTTP 415): {body_text[:500]}", status_code=415
        )
    if status == 429:
        return AnhurError(f"Rate limited (HTTP 429): {body_text[:200]}", status_code=429)
    if status in REDIRECT_STATUSES:
        return AnhurError(
            f"Server returned redirect (HTTP {status}). "
            f"Redirects are disabled to prevent credential leakage.",
            status_code=status,
        )
    if status >= 500:
        return _server_error(status, body_text, path)
    if status >= 400:
        # Junior Tip [2026-11-27]: an unhandled 4xx (405, 408, 410, 413…) used
        # to parse as a success body. Same rule as Go/TypeScript.
        return AnhurQueryError(
            f"Request refused (HTTP {status}): {body_text[:500]}", status_code=status
        )
    return None


def _conflict_error(body_text: str) -> AnhurError:
    """A 409: the full session and the L2 library answers are typed; the rest is not."""
    limit_error = session_record_limit_from_response(409, body_text)
    if limit_error is not None:
        return limit_error
    scope_error = scope_error_from_response(409, body_text)
    if scope_error is not None:
        return scope_error
    return AnhurQueryError(f"Conflict (HTTP 409): {body_text[:500]}", status_code=409)


def _server_error(status: int, body_text: str, path: str) -> AnhurError:
    """A 5xx: retryable by default, with the two typed exceptions decided here.

    Junior Tip [content_integrity is the one PERMANENT 500, 2026-12-13]: the
    server answers ``{"error":"content_integrity"}`` with HTTP 500 when a
    record's stored body fails its integrity check (``handler/service_bridge.go``
    ``writeErrorCode``). Repeating the read returns the same corrupt bytes, so
    the generic "5xx is retryable" rule would send a caller into a loop that can
    never succeed. The code is read from ``error`` (the wire key), not ``code``.
    """
    envelope = decode_error_envelope(body_text)
    if status == 500 and envelope is not None and envelope.code == AnhurContentIntegrityError.CODE:
        return AnhurContentIntegrityError(_path_without_query(path))
    # A partial tenant-library delete carries every leg, decoded from the FULL body.
    scope_error = scope_error_from_response(status, body_text)
    if scope_error is not None:
        return scope_error
    return AnhurError(f"Server error (HTTP {status}): {body_text[:500]}", status_code=status)


def _path_without_query(path: str) -> str:
    """Drop a query string from a path before it goes into a message."""
    return path.split("?", 1)[0]


__all__ = ["error_from_response", "REDIRECT_STATUSES"]
