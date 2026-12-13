"""Client-key impersonation: mint and refresh a short-lived tenant token.

One domain: ``POST /api/v1/client/impersonate`` and the auto-refresh that keeps
the minted token valid for the life of a ``Memory`` built by
``Memory.from_client_key``. The long-lived client key only ever reaches
``/api/v1/client/*``; every data-plane call uses the minted token.

Split out of ``client/__init__.py`` in 4.0.0 (house 300-line cut). The
``from_client_key`` factory stays on ``Memory`` because it must call the
concrete constructor; the token lifecycle it installs lives here.
"""

from datetime import datetime, timezone
from typing import Optional

from .client_key import ClientAPI
from .client_key_errors import AnhurClientAPIResponseError, RESPONSE_CODE_UNEXPECTED
from .client_key_types import ImpersonatedKey
from .connection import HTTPConnection

# Impersonation refresh skew (seconds before expires_at).
_IMPERSONATE_REFRESH_SKEW_SECONDS = 60

#: The server caps a minted token at 24 h; ``from_client_key`` clamps into 1..this.
_MAX_IMPERSONATION_SECONDS = 86400

_IMPERSONATE_PATH = "/api/v1/client/impersonate"


async def _impersonate_tenant(
    *,
    base_url: str,
    client_key: str,
    tenant_id: str,
    expires_in: int = 3600,
    timeout: float = 30.0,
) -> ImpersonatedKey:
    """Mint a short-lived tenant token via ``POST /api/v1/client/impersonate``.

    Junior Tip [one mint path, not two — S7 F15, 2026-12-13]: this used to be a
    hand-rolled aiohttp call with a hardcoded 30 s timeout that turned every
    refusal into a bare ``AnhurError`` (no status, so kind ``transport`` and
    ``retryable=True`` — a 401 looked like a network blip), let
    ``asyncio.TimeoutError`` and ``aiohttp.ClientError`` escape untyped, and
    raised ``json.JSONDecodeError`` on a non-JSON body. ``ClientAPI.impersonate``
    already does this exact request through the client-key transport with the
    error contract applied: non-2xx → ``AnhurClientAPIError`` (status and
    ``code`` kept), no answer → ``AnhurConnectionError`` (timeout/transport),
    an untrusted 2xx → ``AnhurClientAPIResponseError``. Reusing it is the fix.

    Raises:
        AnhurClientAPIError | AnhurConnectionError | AnhurClientAPIResponseError
        (see above); ``AnhurQueryError`` 400 for an empty key or tenant.
    """
    clamped_seconds = min(max(expires_in, 1), _MAX_IMPERSONATION_SECONDS)
    async with ClientAPI(client_key, url=base_url, timeout=timeout) as client_api:
        minted = await client_api.impersonate(tenant_id, ttl_seconds=clamped_seconds)
    if not minted.api_key.startswith("anhur_"):
        # Never install a credential of an unknown shape as the data-plane key.
        raise AnhurClientAPIResponseError(
            "POST", _IMPERSONATE_PATH, RESPONSE_CODE_UNEXPECTED,
            '"api_key" does not look like an AnhurDB key', key_id=minted.key_id,
        )
    return minted


class ImpersonationMixin:
    """Token state and refresh for a ``Memory`` built from a client key."""

    _connection: HTTPConnection
    _client_key: Optional[str]
    _impersonate_tenant_id: Optional[str]
    _impersonate_expires_at: Optional[datetime]
    _impersonate_expires_in: int

    async def _ensure_impersonation_fresh(self) -> None:
        """Re-mint when within skew of expires_at (no-op for tenant keys)."""
        if not self._client_key or not self._impersonate_tenant_id:
            return
        now = datetime.now(timezone.utc)
        expires_at = self._impersonate_expires_at
        if expires_at is not None and expires_at.tzinfo is None:
            expires_at = expires_at.replace(tzinfo=timezone.utc)
        if expires_at is not None:
            remaining = (expires_at - now).total_seconds()
            if remaining > _IMPERSONATE_REFRESH_SKEW_SECONDS:
                return
        minted = await _impersonate_tenant(
            base_url=self._connection.base_url,
            client_key=self._client_key,
            tenant_id=self._impersonate_tenant_id,
            expires_in=self._impersonate_expires_in,
            timeout=self._connection.request_timeout,
        )
        self._connection.set_api_key(minted.api_key)
        self._impersonate_expires_at = minted.expires_at


__all__ = ["ImpersonationMixin", "_impersonate_tenant"]
