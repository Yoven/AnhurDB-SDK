"""Shapes and local rules of the client export surface (``/api/v1/client/export*``).

One domain: ``ExportRequest`` (what to export), ``ExportJobStatus`` (job
answer), ``ExportDownload`` (finished file) and the validation applied before a
request leaves the process. Field names are the server's
(AnhurDB ``docs/API_CLIENT_EXPORT.md``; ``server/handler/client_export*.go``).
Parity: Go ``client/client_key_export_types.go``, TypeScript
``src/clientKeyExportTypes.ts``.
"""

from dataclasses import dataclass, field
from datetime import datetime
from typing import Any, Dict, List, Optional

from .client_key_errors import invalid_param, require_tenant_id

EXPORT_SCOPE_CLIENT = "client"
EXPORT_SCOPE_TENANT = "tenant"
EXPORT_FORMAT_PACKAGE = "package"
EXPORT_FORMAT_EDGE = "edge"

# Edge key length bounds, in UTF-8 bytes (server rule: 16..256).
EDGE_KEY_MIN_BYTES = 16
EDGE_KEY_MAX_BYTES = 256

EXPORT_STATUS_QUEUED = "queued"
EXPORT_STATUS_RUNNING = "running"
EXPORT_STATUS_SUCCEEDED = "succeeded"
EXPORT_STATUS_FAILED = "failed"
EXPORT_STATUS_EXPIRED = "expired"
_TERMINAL_STATUSES = frozenset({EXPORT_STATUS_SUCCEEDED, EXPORT_STATUS_FAILED, EXPORT_STATUS_EXPIRED})


@dataclass
class ExportRequest:
    """The body of ``create_export``.

    Package format: set ``recipients`` (1..10 age public recipients) or
    ``plaintext=True``, never both. Edge format: set ``edge_key`` (``format``
    may stay ``""``) and neither recipients nor plaintext.

    Junior Tip [repr=False on the secret]: a dataclass repr prints every field,
    so ``logger.debug("export %r", request)`` would write the edge key to the
    log. ``edge_key`` is excluded from the generated ``__repr__`` and the
    comparison, and ``__str__`` follows ``__repr__``."""

    scope: str
    tenant_id: str = ""
    recipients: List[str] = field(default_factory=list)
    plaintext: bool = False
    format: str = ""
    edge_key: str = field(default="", repr=False, compare=False)

    def resolved_format(self) -> str:
        """The format the request means: an ``edge_key`` implies edge."""
        if not self.format:
            return EXPORT_FORMAT_EDGE if self.edge_key else EXPORT_FORMAT_PACKAGE
        return self.format

    def validate(self) -> None:
        """Apply the rules the server also enforces (it stays authoritative).

        Junior Tip [no value in a message]: a validation message may state a
        LENGTH but never the edge key or a prefix of it — exception text
        travels into logs, traces and bug reports."""
        if self.scope not in (EXPORT_SCOPE_CLIENT, EXPORT_SCOPE_TENANT):
            raise invalid_param('export scope must be "client" or "tenant"')
        if self.scope == EXPORT_SCOPE_TENANT:
            require_tenant_id(self.tenant_id)
        elif self.tenant_id:
            raise invalid_param('tenant_id is not allowed with export scope "client"')
        resolved = self.resolved_format()
        if resolved == EXPORT_FORMAT_PACKAGE:
            if self.edge_key:
                raise invalid_param('edge_key requires format "edge"')
        elif resolved == EXPORT_FORMAT_EDGE:
            if self.recipients or self.plaintext:
                raise invalid_param("edge_key_exclusive: the edge format excludes recipients and plaintext")
            try:
                length = len(self.edge_key.encode("utf-8"))
            except UnicodeEncodeError:
                raise invalid_param("invalid_edge_key: edge_key must be valid UTF-8") from None
            if length < EDGE_KEY_MIN_BYTES or length > EDGE_KEY_MAX_BYTES:
                raise invalid_param(
                    f"invalid_edge_key: edge_key must be {EDGE_KEY_MIN_BYTES} to {EDGE_KEY_MAX_BYTES} bytes (got {length})"
                )
        else:
            raise invalid_param('export format must be "package" or "edge"')

    def to_wire(self) -> Dict[str, Any]:
        """The JSON object sent to the server. The package format omits
        ``format`` (what servers did before the edge format existed)."""
        body: Dict[str, Any] = {"scope": self.scope}
        if self.tenant_id:
            body["tenant_id"] = self.tenant_id
        if self.resolved_format() == EXPORT_FORMAT_EDGE:
            body["format"] = EXPORT_FORMAT_EDGE
            body["edge_key"] = self.edge_key
            return body
        if self.recipients:
            body["recipients"] = list(self.recipients)
        if self.plaintext:
            body["plaintext"] = True
        return body


@dataclass
class ExportJobStatus:
    """Answer of ``export_status`` (``GET /api/v1/client/export/{job_id}``)."""

    job_id: str
    status: str
    scope: str = ""
    # "package" or "edge"; "" from a server that predates the field.
    format: str = ""
    plaintext: bool = False
    created_at: Optional[datetime] = None
    size_bytes: int = 0
    manifest_sha256: str = ""
    # None until the package exists.
    expires_at: Optional[datetime] = None
    download_url: str = ""
    # Failure text of a "failed" job.
    error: str = ""

    @property
    def is_terminal(self) -> bool:
        """True when the job will not change again."""
        return self.status in _TERMINAL_STATUSES


@dataclass
class ExportDownload:
    """A finished download: ``path`` is the final file (the ``.partial`` file
    was renamed to it), ``bytes`` its size, ``resumed_from`` the offset the
    transfer continued from (0 = fresh start)."""

    path: str
    bytes: int
    resumed_from: int = 0


__all__ = [
    "ExportRequest", "ExportJobStatus", "ExportDownload",
    "EXPORT_SCOPE_CLIENT", "EXPORT_SCOPE_TENANT", "EXPORT_FORMAT_PACKAGE", "EXPORT_FORMAT_EDGE",
    "EXPORT_STATUS_QUEUED", "EXPORT_STATUS_RUNNING", "EXPORT_STATUS_SUCCEEDED",
    "EXPORT_STATUS_FAILED", "EXPORT_STATUS_EXPIRED",
]
