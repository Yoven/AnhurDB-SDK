"""ADR-0049 §9: validity fields on the L4 hit and the ``acervo_as_of`` request day.
Parity: Go ``client/acervo_as_of_test.go``, TypeScript ``src/test/acervoAsOf.test.ts``.
"""

from typing import Any, Dict, List

from aiohttp import web
from aiohttp.test_utils import AioHTTPTestCase, unittest_run_loop

from anhurdb import (
    Memory,
    SEARCH_SCOPE_LIBRARY_ALL,
    SEARCH_SCOPE_PUBLIC_LIBRARY,
    sessions_all,
)
from anhurdb.client.exceptions import AnhurError

BASE_DETAIL: Dict[str, Any] = {
    "integrator": "op1",
    "especializacao": "trabalhista",
    "acervo_version": "v1",
    "doc_key": "d",
    "tipo": "lei",
}
BAD_DAYS = ["2026-1-5", "2026-01-05T00:00:00Z", " 2026-01-05", "1899-12-31", "2100-01-01", "not-a-date"]


def hit(detail: Dict[str, Any]) -> Dict[str, Any]:
    return {
        "results": [
            {
                "record": {"id": 7, "uuid": "u", "summary": "Art. 1"},
                "similarity": 0.5,
                "provenance": "public_library",
                "provenance_detail": detail,
            }
        ]
    }


class TestAcervoAsOf(AioHTTPTestCase):
    async def get_application(self) -> web.Application:
        app = web.Application()
        self.search_reply: Dict[str, Any] = {"results": []}
        self.bodies: List[Dict[str, Any]] = []

        async def search(request: web.Request) -> web.Response:
            self.bodies.append(await request.json())
            return web.json_response(self.search_reply)

        app.router.add_post("/api/v1/search", search)
        return app

    def _memory(self) -> Memory:
        return Memory(api_key="key", url=f"http://localhost:{self.server.port}", user_id="u1")

    @unittest_run_loop
    async def test_validity_fields_decode_and_absent_means_no_bound(self) -> None:
        self.search_reply = hit(
            {**BASE_DETAIL, "source_url": "https://example.org/lei", "valid_from": "2020-01-01", "valid_to": "2024-12-31"}
        )
        async with self._memory() as memory:
            results = await memory.search("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY)
            detail = results[0].provenance_detail
            assert detail is not None
            self.assertEqual((detail.source_url, detail.valid_from, detail.valid_to),
                             ("https://example.org/lei", "2020-01-01", "2024-12-31"))
            self.search_reply = hit(dict(BASE_DETAIL))
            results = await memory.search("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY)
        detail = results[0].provenance_detail
        assert detail is not None
        self.assertEqual((detail.source_url, detail.valid_from, detail.valid_to), ("", "", ""))

    @unittest_run_loop
    async def test_acervo_as_of_is_sent_with_its_exact_key(self) -> None:
        async with self._memory() as memory:
            await memory.search("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY,
                                acervo_as_of="2023-06-30")
            await memory.search_public_library("q", sessions_all(), acervo_as_of="2023-06-30")
            await memory.search_library_all("q", sessions_all(), acervo_as_of="2023-06-30")
            await memory.search_library_all("q", sessions_all())
        self.assertEqual(self.bodies[0]["acervo_as_of"], "2023-06-30")
        self.assertEqual(self.bodies[1]["acervo_as_of"], "2023-06-30")
        self.assertEqual(self.bodies[2]["acervo_as_of"], "2023-06-30")
        self.assertEqual(self.bodies[2]["scope"], SEARCH_SCOPE_LIBRARY_ALL)
        self.assertNotIn("acervo_as_of", self.bodies[3])

    @unittest_run_loop
    async def test_refused_locally_for_other_scopes_and_malformed_days(self) -> None:
        async with self._memory() as memory:
            for scope in ("sessions", "shared_all", "tenant_shared"):
                with self.assertRaises(AnhurError):
                    await memory.search("q", sessions_all(), scope=scope, acervo_as_of="2023-06-30")
            for bad_day in BAD_DAYS:
                with self.assertRaises(AnhurError, msg=bad_day):
                    await memory.search_public_library("q", sessions_all(), acervo_as_of=bad_day)
        self.assertEqual(self.bodies, [])
