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

from .connection import HTTPConnection
from .acervo_scopes import SEARCH_SCOPE_LIBRARY_ALL, SEARCH_SCOPE_PUBLIC_LIBRARY
from .search import HybridSearchMixin
from ..models import AcervoSubscription, SearchResult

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
