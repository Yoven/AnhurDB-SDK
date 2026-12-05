"""The ADR-0048 L4 acervo contract through the real transport: scopes, ``specializations``,
the new response blocks, the subscription read, batch-content with ``public_library`` and the
``acervo_read_only`` refusal. Parity: Go ``client/acervo_test.go``, TypeScript
``src/test/acervo.test.ts``.

Wire shapes copied from AnhurDB feat(acervo) fee3fa9c: server/model/acervo_search.go,
server/model/record.go (SearchRequest.Specializations, RetrievalMeta.RefusedSpecializations /
Acervo, SearchResult.ProvenanceDetail), handler/acervo_subscription.go (viewOf) and
handler/search_scope_request.go (writeScopeLegError adds code acervo_read_only, HTTP 400).
"""

import json
import unittest
from typing import Any, Dict, List

from aiohttp import web
from aiohttp.test_utils import AioHTTPTestCase, unittest_run_loop

from anhurdb import (
    AnhurAcervoReadOnlyError,
    Memory,
    SCOPE_PUBLIC_LIBRARY,
    SEARCH_SCOPE_LIBRARY_ALL,
    SEARCH_SCOPE_PUBLIC_LIBRARY,
    sessions_all,
)
from anhurdb.client.exceptions import AnhurError, AnhurQueryError

ACERVO_RESPONSE: Dict[str, Any] = {
    "results": [
        {
            "record": {"id": 7, "uuid": "acervo-op1-trabalhista", "summary": "Art. 1"},
            "similarity": 0.5,
            "provenance": "public_library",
            "scope": "public_library",
            "provenance_detail": {
                "integrator": "op1",
                "especializacao": "trabalhista",
                "acervo_version": "v000042",
                "doc_key": "lei-1",
                "tipo": "lei",
            },
        }
    ],
    "retrieval": {
        "degraded": False,
        "refused_specializations": ["tributario"],
        "acervo": {"ran": True, "degraded": False, "integrator": "op1", "version": "v000042"},
    },
}
READ_ONLY_400 = json.dumps(
    {"error": 'scope "public_library": the public library (L4 acervo) is read-only', "code": "acervo_read_only"}
)


class TestAcervo(AioHTTPTestCase):
    async def get_application(self) -> web.Application:
        app = web.Application()
        self.search_bodies: List[Dict[str, Any]] = []
        self.batch_queries: List[str] = []
        self.search_reply: Dict[str, Any] = {"results": []}
        self.search_status = 200
        self.search_text = ""

        async def search(request: web.Request) -> web.Response:
            self.search_bodies.append(await request.json())
            if self.search_text:
                return web.Response(status=self.search_status, text=self.search_text, content_type="application/json")
            return web.json_response(self.search_reply)

        async def subscription(request: web.Request) -> web.Response:
            return web.json_response({"integrator": "op1", "home": ["civil"], "consultable": None})

        async def batch(request: web.Request) -> web.Response:
            self.batch_queries.append(request.query_string)
            return web.json_response({"7": "Art. 1 text", "9": {"chapter_title": "C", "text": "t"}})

        app.router.add_post("/api/v1/search", search)
        app.router.add_get("/api/v1/acervo/subscription", subscription)
        app.router.add_post("/api/v1/records/batch-content", batch)
        return app

    def _memory(self) -> Memory:
        return Memory(api_key="key", url=f"http://localhost:{self.server.port}", user_id="u1")

    @unittest_run_loop
    async def test_specializations_reach_the_wire_only_when_set(self) -> None:
        async with self._memory() as memory:
            await memory.search_public_library("q", sessions_all(), specializations=["trabalhista", "civil"])
            await memory.search_library_all("q", sessions_all())
        self.assertEqual(self.search_bodies[0]["scope"], SEARCH_SCOPE_PUBLIC_LIBRARY)
        self.assertEqual(self.search_bodies[0]["specializations"], ["trabalhista", "civil"])
        self.assertEqual(self.search_bodies[1]["scope"], SEARCH_SCOPE_LIBRARY_ALL)
        self.assertNotIn("specializations", self.search_bodies[1])

    @unittest_run_loop
    async def test_specializations_outside_the_acervo_scopes_are_refused_locally(self) -> None:
        async with self._memory() as memory:
            for scope in ("sessions", "shared_all", "tenant_shared"):
                with self.assertRaises(AnhurError) as refused:
                    await memory.search("q", sessions_all(), scope=scope, specializations=["trabalhista"])
                self.assertEqual(refused.exception.kind, AnhurError.KIND_INVALID_REQUEST)
            with self.assertRaises(AnhurError):
                await memory.search_public_library("q", sessions_all(), specializations=["  "])
            with self.assertRaises(AnhurError):
                await memory.search_public_library("q", sessions_all(), specializations="trabalhista")
        self.assertEqual(self.search_bodies, [], "a refused call must not reach the server")

    @unittest_run_loop
    async def test_acervo_response_blocks_are_decoded(self) -> None:
        self.search_reply = ACERVO_RESPONSE
        async with self._memory() as memory:
            envelope = await memory.search_with_retrieval("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY)
        detail = envelope.results[0].provenance_detail
        self.assertIsNotNone(detail)
        assert detail is not None
        self.assertEqual(
            (detail.integrator, detail.especializacao, detail.acervo_version, detail.doc_key, detail.tipo),
            ("op1", "trabalhista", "v000042", "lei-1", "lei"),
        )
        assert envelope.retrieval is not None
        self.assertEqual(envelope.retrieval.refused_specializations, ["tributario"])
        assert envelope.retrieval.acervo is not None
        self.assertTrue(envelope.retrieval.acervo.ran)
        self.assertEqual(envelope.retrieval.acervo.version, "v000042")

    @unittest_run_loop
    async def test_library_scopes_are_exempt_from_the_empty_mode_failure(self) -> None:
        self.search_reply = {"results": [], "retrieval": {"degraded": False}}
        async with self._memory() as memory:
            for scope in (SEARCH_SCOPE_PUBLIC_LIBRARY, SEARCH_SCOPE_LIBRARY_ALL):
                with self.assertWarns(RuntimeWarning):
                    await memory.search("q", sessions_all(), scope=scope, mode="semantic")
            with self.assertRaises(AnhurError):
                await memory.search("q", sessions_all(), scope="tenant_shared", mode="semantic")

    @unittest_run_loop
    async def test_get_acervo_subscription(self) -> None:
        async with self._memory() as memory:
            subscription = await memory.get_acervo_subscription()
        self.assertEqual(subscription.integrator, "op1")
        self.assertEqual(subscription.home, ["civil"])
        self.assertEqual(subscription.consultable, [])

    @unittest_run_loop
    async def test_batch_content_accepts_public_library_and_other_calls_refuse_it(self) -> None:
        async with self._memory() as memory:
            contents = await memory.batch_read_content([7, 9, 11], scope=SCOPE_PUBLIC_LIBRARY)
            self.assertEqual(self.batch_queries, ["scope=public_library"])
            self.assertEqual(sorted(contents), ["7", "9"])
            with self.assertRaises(AnhurQueryError):
                await memory.get(7, scope=SCOPE_PUBLIC_LIBRARY)
            with self.assertRaises(AnhurQueryError):
                await memory.delete(7, scope=SCOPE_PUBLIC_LIBRARY)
        self.assertEqual(len(self.batch_queries), 1)

    @unittest_run_loop
    async def test_acervo_read_only_is_typed_and_a_plain_400_stays_generic(self) -> None:
        self.search_status, self.search_text = 400, READ_ONLY_400
        async with self._memory() as memory:
            with self.assertRaises(AnhurAcervoReadOnlyError) as refused:
                await memory.search("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY)
            self.assertIsInstance(refused.exception, AnhurQueryError)
            self.assertEqual(refused.exception.kind, AnhurError.KIND_INVALID_REQUEST)
            self.assertEqual(refused.exception.status_code, 400)
            self.assertFalse(refused.exception.retryable)

            self.search_text = json.dumps({"error": "invalid scope"})
            with self.assertRaises(AnhurQueryError) as generic:
                await memory.search("q", sessions_all())
            self.assertNotIsInstance(generic.exception, AnhurAcervoReadOnlyError)


if __name__ == "__main__":
    unittest.main()
