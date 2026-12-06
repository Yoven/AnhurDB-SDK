"""The L4 acervo (ADR-0048): scope shortcuts, ``specializations`` check, subscription read.

One domain in one sentence: everything the SDK adds so a consumer can search the shared
public library and read which especializacoes its tenant may name. Parity: Go
``client/acervo.go``, TypeScript ``src/acervo.ts``.

Junior Tip [the SDK never picks these scopes for you]: ``search_shared``
(``scope=shared_all``) is unchanged and never reads the acervo. A consumer that wants it
asks by name — ``search_public_library`` / ``search_library_all`` — so an existing
integration cannot start paying for (or leaking into) a plane it never asked for.
"""

from typing import Any, List, Sequence
from urllib.parse import quote

from .connection import HTTPConnection
from .acervo_scopes import SEARCH_SCOPE_LIBRARY_ALL, SEARCH_SCOPE_PUBLIC_LIBRARY
from .search import HybridSearchMixin
from .exceptions import AnhurError
from ..models import AcervoPage, AcervoSubscription, SearchResult

#: Page variants the server serves; ``webp`` is its default.
ACERVO_PAGE_VARIANTS = ("webp", "thumb", "text")

class AcervoMixin(HybridSearchMixin):
    """The acervo shortcuts and the subscription read; mixed into ``Memory``."""

    _connection: HTTPConnection

    async def search_public_library(
        self, query: str, sessions: Sequence[str], **kwargs: Any
    ) -> List[SearchResult]:
        """Search ONLY the integrator acervo (``scope=public_library``).

        ``sessions`` is mandatory — see ``search``. Pass ``specializations=[...]`` to name
        the partitions. A caller-supplied ``scope`` is overridden: the method name is the
        promise, as for every other ``search_*`` wrapper."""
        kwargs.pop("scope", None)
        return await self.search(query, sessions, scope=SEARCH_SCOPE_PUBLIC_LIBRARY, **kwargs)

    async def search_library_all(
        self, query: str, sessions: Sequence[str], **kwargs: Any
    ) -> List[SearchResult]:
        """Search tenant_shared + client_shared + the acervo (``scope=library_all``).

        ``sessions`` is mandatory — see ``search``."""
        kwargs.pop("scope", None)
        return await self.search(query, sessions, scope=SEARCH_SCOPE_LIBRARY_ALL, **kwargs)

    async def get_acervo_subscription(self) -> AcervoSubscription:
        """Read the authenticated tenant's OWN acervo subscription
        (``GET /api/v1/acervo/subscription``) so an integrator can validate its
        especializacao names before searching. Read-only: a read_only or l1_only key may
        call it. A tenant with no subscription gets ``integrator == ""`` and empty lists."""
        data = await self._connection.get("/api/v1/acervo/subscription")
        if not isinstance(data, dict):
            return AcervoSubscription()
        return AcervoSubscription(
            integrator=str(data.get("integrator") or ""),
            home=list(data.get("home") or []),
            consultable=list(data.get("consultable") or []),
        )

    async def get_acervo_page(
        self, doc_key: str, page_number: int, variant: str = "webp"
    ) -> AcervoPage:
        """Open ONE page of an acervo hit
        (``GET /api/v1/acervo/pages/{doc_key}/{page_number}?variant=...``).

        ``doc_key`` / ``page_number`` come from ``hit.provenance_detail`` (``doc_key``,
        ``page_start``, ``page_prev``, ``page_next``). ``variant`` is ``webp`` (default),
        ``thumb`` (both ``image/webp``) or ``text`` (``text/plain``).

        Junior Tip [404 means "not for you OR not there"]: the server answers an
        unsubscribed tenant, a bad parameter and a missing page with the SAME 404 (no
        existence oracle), so an ``AnhurQueryError`` 404 here is never worth retrying.

        Raises:
            AnhurError: ``INVALID_PARAM`` (invalid_request) for an empty ``doc_key``,
                ``page_number < 1`` or an unknown ``variant`` — no request is sent.
        """
        if not isinstance(doc_key, str) or not doc_key.strip():
            raise AnhurError(
                "INVALID_PARAM: 'doc_key' must not be empty",
                kind=AnhurError.KIND_INVALID_REQUEST,
            )
        if isinstance(page_number, bool) or not isinstance(page_number, int) or page_number < 1:
            raise AnhurError(
                f"INVALID_PARAM: 'page_number' must be an integer >= 1 (pages are 1-based), "
                f"got {page_number!r}",
                kind=AnhurError.KIND_INVALID_REQUEST,
            )
        if variant not in ACERVO_PAGE_VARIANTS:
            raise AnhurError(
                f"INVALID_PARAM: 'variant' must be one of {list(ACERVO_PAGE_VARIANTS)}, "
                f"got {variant!r}",
                kind=AnhurError.KIND_INVALID_REQUEST,
            )
        # safe="": a "/" inside a URL doc_key must stay in ONE path segment (%2F).
        path = f"/api/v1/acervo/pages/{quote(doc_key, safe='')}/{page_number}"
        content, content_type = await self._connection.get_bytes(path, {"variant": variant})
        return AcervoPage(content=content, content_type=content_type)
