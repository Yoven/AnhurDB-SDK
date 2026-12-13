from typing import Optional


class AnhurError(Exception):
    """Base exception for all AnhurDB errors.

    ``status_code`` carries the HTTP status when the error came from an HTTP
    response (``None`` otherwise). It exists so callers can branch on the REAL
    status instead of parsing the message string — e.g. ``wait_for_upload``
    treats a transient 404 (read-your-writes lag) as "pending" without string
    matching. Additive and backward-compatible: ``AnhurError("msg")`` still
    works everywhere.
    """

    # Junior Tip [kind + retryable, 2026-08-13]: a benchmark run died on an
    # error whose message was the empty string and whose status was None — an
    # asyncio.TimeoutError that escaped the aiohttp.ClientError handler. Callers
    # cannot decide anything from that. Every error now carries a non-empty
    # message, a kind, and an explicit retryable flag, so nobody has to
    # re-derive "is this worth retrying" by parsing strings.
    #
    # Retryable does NOT mean safe to retry automatically for writes: a timeout
    # on a write means the server may or may not have committed it. The SDK
    # never auto-retries writes; idempotency is the caller's decision.
    KIND_AUTH = "auth"
    KIND_INVALID_REQUEST = "invalid_request"
    KIND_NOT_FOUND = "not_found"
    KIND_CONFLICT = "conflict"
    KIND_RATE_LIMITED = "rate_limited"
    KIND_UNAVAILABLE = "unavailable"
    KIND_TIMEOUT = "timeout"
    KIND_TRANSPORT = "transport"
    KIND_SERVER = "server"

    _RETRYABLE_KINDS = frozenset(
        {KIND_RATE_LIMITED, KIND_UNAVAILABLE, KIND_TIMEOUT, KIND_TRANSPORT, KIND_SERVER}
    )

    #: The server's machine code (``body.error``) when a typed subclass decoded
    #: one; ``None`` otherwise. Junior Tip [class attribute, not set in
    #: ``__init__``, 2026-12-13]: subclasses assign ``self.code`` AFTER calling
    #: this constructor; a base-class assignment here would be harmless today but
    #: would silently erase the code of any subclass that ever assigned first.
    code: Optional[str] = None

    def __init__(
        self,
        message: str = "",
        status_code: Optional[int] = None,
        kind: Optional[str] = None,
    ):
        resolved_kind = kind or self._kind_from_status(status_code)
        if not message:
            message = self._default_message(resolved_kind, status_code)
        super().__init__(message)
        self.message = message
        self.status_code = status_code
        self.kind = resolved_kind
        self.retryable = resolved_kind in self._RETRYABLE_KINDS

    @staticmethod
    def _kind_from_status(status_code: Optional[int]) -> str:
        """Classify by HTTP status. No status means the request never landed."""
        if status_code is None:
            return AnhurError.KIND_TRANSPORT
        if status_code == 401 or status_code == 403:
            return AnhurError.KIND_AUTH
        if status_code == 404:
            return AnhurError.KIND_NOT_FOUND
        if status_code == 409:
            return AnhurError.KIND_CONFLICT
        if status_code == 429:
            return AnhurError.KIND_RATE_LIMITED
        if status_code == 503:
            return AnhurError.KIND_UNAVAILABLE
        if 400 <= status_code < 500:
            return AnhurError.KIND_INVALID_REQUEST
        if status_code >= 500:
            return AnhurError.KIND_SERVER
        return AnhurError.KIND_SERVER

    @staticmethod
    def _default_message(kind: str, status_code: Optional[int]) -> str:
        """A message is never empty — an unexplained failure is unactionable."""
        if kind == AnhurError.KIND_TIMEOUT:
            return "request timed out (the server may still have processed it)"
        if kind == AnhurError.KIND_TRANSPORT:
            return "could not reach AnhurDB"
        if kind == AnhurError.KIND_UNAVAILABLE:
            return "service temporarily unavailable — retry"
        if status_code is not None:
            return "AnhurDB request failed (HTTP %d)" % status_code
        return "AnhurDB request failed"


class AnhurAuthError(AnhurError):
    """Raised when authentication fails (e.g., invalid API key)."""
    pass


class AnhurQueryError(AnhurError):
    """Raised when a query is invalid or rejected by the server."""
    pass


class AnhurInvalidArgumentError(AnhurQueryError, ValueError):
    """A local argument refusal: raised BEFORE any request leaves the process.

    Junior Tip [why it is also a ValueError, 2026-12-13 — S7 F03]: these refusals
    were ``ValueError`` up to 4.2.0. Moving them to the contract's 400 query error
    must not break a caller who wrote ``except ValueError``; inheriting both keeps
    ``except ValueError``, ``except AnhurQueryError`` and ``except AnhurError``
    all working, with kind ``invalid_request`` and ``retryable=False``.
    """
    pass


class AnhurConnectionError(AnhurError):
    """Raised when the client cannot reach the AnhurDB server."""
    pass


class AnhurUploadWaitTimeout(AnhurError):
    """Raised by ``wait_for_upload`` when the upload did not reach a terminal
    status within the timeout. Parity: Go ``ErrUploadWaitTimeout`` /
    TypeScript ``AnhurUploadWaitTimeout``."""
    pass


class AnhurExportWaitTimeout(AnhurError):
    """Raised by ``wait_for_export`` when the job did not reach a terminal
    status within the timeout. Parity: Go ``ErrExportWaitTimeout`` /
    TypeScript ``AnhurExportWaitTimeout``."""
    pass


class AnhurSessionRecordLimitError(AnhurQueryError):
    """Raised when AnhurDB refuses a write because the target session already
    holds its maximum number of records (ADR-0033). Parity: Go
    ``*SessionRecordLimitError`` / ``ErrSessionRecordLimit``, TypeScript
    ``AnhurSessionRecordLimitError``.

    Recognised by HTTP 409 with ``code == "session_record_limit"`` only (the
    server always sends ``limit``/``count``/``session_uuid`` with it, so all
    three are required here). The text-only 409 of pre-ADR-0033 servers is no
    longer typed — removed in 4.0.0, see ``client/session_limit.py``.

    Junior Tip [non-retryable is not "drop it"]: repeating the same write into
    the same session gets the same refusal until the cap changes server-side,
    so ``retryable`` is False. A caller that must not lose the write keeps it
    and retries LATER; writing it into another session to dodge the cap would
    merge two conversations. Subclassing ``AnhurQueryError`` keeps every
    existing ``except AnhurQueryError`` / ``status_code == 409`` branch working.
    """

    code: str  # narrowed from AnhurError.code: this subclass always sets a string

    CODE = "session_record_limit"

    def __init__(
        self,
        message: str,
        session_uuid: str,
        limit: int,
        count: int,
        server_message: str = "",
    ):
        super().__init__(message, status_code=409, kind=AnhurError.KIND_CONFLICT)
        self.session_uuid = session_uuid
        self.limit = limit
        self.count = count
        self.server_message = server_message
        self.code = self.CODE


class AnhurTenantLibraryCollisionError(AnhurQueryError):
    """The caller's tenant library store ``{c}_{t}_lib`` is the registered store
    of ANOTHER tenant (a legacy tenant named ``<t>_lib``), so the server refuses
    every tenant_shared search, by-id call, upload and delete for this caller
    (ADR-0029). HTTP 409 with ``code == "tenant_library_collision"`` on every
    door, upload included. The code is the only signal: the sentence match and
    the upload-400 branch for pre-4574c4d servers were removed in 4.0.0.
    Parity: Go ``*TenantLibraryCollisionError`` / ``ErrTenantLibraryCollision``,
    TypeScript ``AnhurTenantLibraryCollisionError``.

    ``retryable`` is always False: the same request is refused until an operator
    renames one of the two tenants. It is never the session-record-limit 409.
    """

    def __init__(self, message: str, status_code: int, server_message: str = ""):
        super().__init__(message, status_code=status_code)
        self.server_message = server_message
        self.retryable = False


class AnhurAcervoReadOnlyError(AnhurQueryError):
    """A write named scope ``public_library`` or ``library_all`` (ADR-0048). HTTP 400 with
    ``code == "acervo_read_only"`` (gRPC: InvalidArgument, ErrorInfo reason
    ``ACERVO_READ_ONLY``). Parity: Go ``*AcervoReadOnlyError`` / ``ErrAcervoReadOnly``,
    TypeScript ``AnhurAcervoReadOnlyError``.

    ``retryable`` is always False: the acervo is published by the integrator through the
    lake, never through a tenant API, so the same write is refused every time.
    """

    def __init__(self, message: str, status_code: int = 400, server_message: str = ""):
        super().__init__(message, status_code=status_code)
        self.server_message = server_message
        self.retryable = False


class AnhurUploadStatusAmbiguousError(AnhurQueryError):
    """An unscoped upload-status poll matched a file row in more than one plane
    (HTTP 409). Pass ``scope=upload_result.scope``. Not retryable. Parity: Go
    ``*UploadStatusAmbiguousError``, TypeScript ``AnhurUploadStatusAmbiguousError``.
    """

    def __init__(self, message: str, server_message: str = ""):
        super().__init__(message, status_code=409, kind=AnhurError.KIND_CONFLICT)
        self.server_message = server_message


class AnhurLibraryDeletePartialError(AnhurError):
    """A tenant-library ``delete_file`` ran on its two stores (two Raft groups,
    no cross-group transaction) and at least one failed: HTTP 500 with
    ``partial: true``. ``legs`` holds EVERY leg's outcome (``DeleteFileLeg``),
    the successful ones too. Parity: Go ``*LibraryDeletePartialError``,
    TypeScript ``AnhurLibraryDeletePartialError``.

    Junior Tip [retryable on purpose]: the server's delete is keyed by
    (session, prefix) and is idempotent, and a leg already emptied is not
    dispatched again, so repeating the same call is the documented recovery.
    """

    def __init__(self, message: str, legs: Optional[list] = None, server_message: str = ""):
        super().__init__(message, status_code=500, kind=AnhurError.KIND_SERVER)
        self.legs = list(legs or [])
        self.server_message = server_message


class AnhurContentIntegrityError(AnhurError):
    """A record's stored body failed the server's integrity check: HTTP 500 with
    ``{"error": "content_integrity"}`` (``code == "content_integrity"``).

    Kind ``server`` like any 500, but ``retryable`` is always False: the stored
    bytes are what they are, so the same read fails the same way every time.
    Parity: Go and TypeScript expose the same code (SDK_ERROR_CONTRACT.md,
    2026-12-13 amendment).
    """

    code: str  # narrowed from AnhurError.code: this subclass always sets a string

    CODE = "content_integrity"

    def __init__(self, path: str):
        super().__init__(
            f"Content failed integrity verification (HTTP 500): {path}",
            status_code=500,
            kind=AnhurError.KIND_SERVER,
        )
        self.code = self.CODE
        self.retryable = False


class AnhurUnexpectedResponseError(AnhurError):
    """A 2xx answer that is not the route's JSON object envelope (4.0.0).

    Kind ``"server"``, no status code. ``route`` is the route TEMPLATE (e.g.
    ``/api/v1/chats/{uuid}``) and ``key`` the list key the envelope must carry.
    The message is byte-identical to Go ``*UnexpectedResponseError`` and
    TypeScript ``AnhurUnexpectedResponseError``. Rule and routes:
    ``anhurdb/client/envelope.py``.
    """

    def __init__(self, route: str, key: str):
        super().__init__(
            f'unexpected response from GET {route}: expected a JSON object with "{key}"',
            kind=AnhurError.KIND_SERVER,
        )
        self.route = route
        self.key = key
