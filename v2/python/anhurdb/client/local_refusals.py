"""Local argument refusals, and the URL path segments built from caller strings.

Domain, in one sentence: what a public method refuses BEFORE any request leaves
the process, and how a caller-supplied value is made safe to place in a path.

Junior Tip [one error class for every local refusal, 2026-12-13 — S7 F03]: these
refusals used to be ``ValueError``, a bare ``AnhurError`` (no status, so kind
``transport`` and ``retryable=True``) or ``AnhurConnectionError``. A caller who
wrote ``except AnhurError`` missed the first, and a retry loop that trusted
``.retryable`` repeated the second forever — a call that can never succeed. The
error contract (``v2/SDK_ERROR_CONTRACT.md``) says a refusal made before the
request is the 400 query error: ``AnhurQueryError`` with ``status_code=400``,
kind ``invalid_request``, ``retryable=False`` — the same thing Go's client-side
``*APIError`` and TypeScript's ``AnhurQueryError(…, 400)`` carry.

Junior Tip [why every path value is escaped, 2026-12-13 — S7 F07]: a session
uuid is a caller string. Placed raw in ``/api/v1/sessions/{uuid}/history``, a
``/`` re-routes the request to another path and a ``?`` turns the rest into a
query string the server reads as parameters. ``quote(value, safe="")`` keeps the
whole value inside ONE path segment, exactly like Go ``url.PathEscape`` and
TypeScript ``encodeURIComponent``.
"""

from urllib.parse import quote

from .exceptions import AnhurInvalidArgumentError, AnhurQueryError


def invalid_argument(method: str, problem: str) -> AnhurQueryError:
    """Build the refusal for an argument that can never succeed.

    Args:
        method:  The public method name as the caller typed it (``"search"``).
        problem: What is wrong, naming the argument (``"query cannot be empty"``).

    Returns:
        ``AnhurQueryError("INVALID_PARAM: <method>: <problem>", status_code=400)``
        — built, not raised, so each call site stays a plain ``raise``.
    """
    return AnhurInvalidArgumentError(f"INVALID_PARAM: {method}: {problem}", status_code=400)


def require_path_value(method: str, argument_name: str, value: object) -> str:
    """Refuse an empty path value and return it escaped as ONE path segment.

    Args:
        method:        The public method name, for the message.
        argument_name: The parameter name, for the message (``"session_uuid"``).
        value:         What the caller passed.

    Returns:
        The percent-escaped segment (``quote(value, safe="")``).

    Raises:
        AnhurQueryError: 400 ``INVALID_PARAM: <method>: <argument> is required``
            when the value is not a non-empty string. Whitespace is NOT
            trimmed: Go and TypeScript refuse only the empty string, and a
            value the caller typed is escaped, never rewritten.

    Junior Tip [refuse empty instead of sending it]: an empty uuid builds
    ``/api/v1/sessions//history``, which some routers collapse to another
    route. A request whose path the caller never meant to address is worse than
    a refusal, so the empty case never leaves the process.
    """
    if not isinstance(value, str) or value == "":
        raise invalid_argument(method, f"{argument_name} is required")
    return quote(value, safe="")


__all__ = ["invalid_argument", "require_path_value"]
