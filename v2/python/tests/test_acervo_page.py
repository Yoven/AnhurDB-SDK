"""ADR-0049 page fields of ``AcervoProvenance`` and ``get_acervo_page`` through the real
transport. Parity: Go ``client/acervo_page_test.go``, TypeScript ``src/test/acervoPage.test.ts``.
"""

import unittest
from typing import Any, Dict, List

from aiohttp import web
from aiohttp.test_utils import AioHTTPTestCase, unittest_run_loop

from anhurdb import Memory, SEARCH_SCOPE_PUBLIC_LIBRARY, sessions_all
from anhurdb.client.exceptions import AnhurAuthError, AnhurError, AnhurQueryError

BASE_DETAIL: Dict[str, Any] = {
    "integrator": "op1",
    "especializacao": "trabalhista",
    "acervo_version": "v000042",
    "doc_key": "sha256:abc123",
    "tipo": "lei",
}
PAGE_FIELDS: Dict[str, Any] = {
    "page_start": 3,
    "page_end": 4,
    "has_page_image": True,
    "page_prev": 2,
    "page_next": 5,
    "document_title": "CLT",
    "document_filename": "clt.pdf",
}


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


class TestAcervoPage(AioHTTPTestCase):
    async def get_application(self) -> web.Application:
        app = web.Application()
        self.search_reply: Dict[str, Any] = {"results": []}
        self.seen: List[Dict[str, str]] = []
        self.page_status = 200

        async def search(request: web.Request) -> web.Response:
            return web.json_response(self.search_reply)

        async def page(request: web.Request) -> web.Response:
            self.seen.append(
                {
                    "raw_path": request.raw_path,
                    "doc_key": request.match_info["doc_key"],
                    "variant": request.query.get("variant", ""),
                    "key": request.headers.get("X-API-Key", ""),
                }
            )
            if self.page_status != 200:
                return web.json_response({"error": "x", "code": "page_not_found"}, status=self.page_status)
            if request.query.get("variant") == "text":
                return web.Response(body="Art. 1".encode(), content_type="text/plain", charset="utf-8")
            return web.Response(body=b"\x00RIFFwebp\xff", content_type="image/webp")

        app.router.add_post("/api/v1/search", search)
        app.router.add_get("/api/v1/acervo/pages/{doc_key}/{page_number}", page)
        return app

    def _memory(self) -> Memory:
        return Memory(api_key="key", url=f"http://localhost:{self.server.port}", user_id="u1")

    @unittest_run_loop
    async def test_every_page_field_is_decoded(self) -> None:
        self.search_reply = hit({**BASE_DETAIL, **PAGE_FIELDS})
        async with self._memory() as memory:
            results = await memory.search("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY)
        detail = results[0].provenance_detail
        assert detail is not None
        self.assertEqual(
            (detail.page_start, detail.page_end, detail.has_page_image, detail.page_prev,
             detail.page_next, detail.document_title, detail.document_filename),
            (3, 4, True, 2, 5, "CLT", "clt.pdf"),
        )

    @unittest_run_loop
    async def test_absent_page_fields_decode_to_no_page(self) -> None:
        self.search_reply = hit(dict(BASE_DETAIL))
        async with self._memory() as memory:
            results = await memory.search("q", sessions_all(), scope=SEARCH_SCOPE_PUBLIC_LIBRARY)
        detail = results[0].provenance_detail
        assert detail is not None
        self.assertEqual(
            (detail.page_start, detail.page_end, detail.has_page_image, detail.page_prev,
             detail.page_next, detail.document_title, detail.document_filename),
            (0, 0, False, 0, 0, "", ""),
        )

    @unittest_run_loop
    async def test_get_acervo_page_url_bytes_and_content_type(self) -> None:
        async with self._memory() as memory:
            page = await memory.get_acervo_page("sha256:abc/def", 3, "thumb")
            text_page = await memory.get_acervo_page("sha256:abc", 1, "text")
            default_page = await memory.get_acervo_page("sha256:abc", 2)
        self.assertEqual(self.seen[0]["raw_path"], "/api/v1/acervo/pages/sha256:abc%2Fdef/3?variant=thumb")
        self.assertEqual(self.seen[0]["doc_key"], "sha256:abc/def")
        self.assertEqual(self.seen[0]["key"], "key")
        self.assertEqual(page.content, b"\x00RIFFwebp\xff")
        self.assertEqual(page.content_type, "image/webp")
        self.assertEqual(text_page.content, b"Art. 1")
        self.assertTrue(text_page.content_type.startswith("text/plain"))
        self.assertEqual(self.seen[2]["variant"], "webp")
        self.assertEqual(default_page.content_type, "image/webp")

    @unittest_run_loop
    async def test_get_acervo_page_maps_404_and_403(self) -> None:
        async with self._memory() as memory:
            self.page_status = 404
            with self.assertRaises(AnhurQueryError) as missing:
                await memory.get_acervo_page("sha256:abc", 1)
            self.assertEqual(missing.exception.status_code, 404)
            self.assertEqual(missing.exception.kind, AnhurError.KIND_NOT_FOUND)
            self.assertFalse(missing.exception.retryable)
            self.page_status = 403
            with self.assertRaises(AnhurAuthError) as refused:
                await memory.get_acervo_page("sha256:abc", 1)
            self.assertEqual(refused.exception.status_code, 403)
            self.assertFalse(refused.exception.retryable)

    @unittest_run_loop
    async def test_get_acervo_page_validates_locally(self) -> None:
        async with self._memory() as memory:
            for doc_key, page_number, variant in (("", 1, "webp"), ("sha256:a", 0, "webp"),
                                                  ("sha256:a", -1, "webp"), ("sha256:a", 1, "png")):
                with self.assertRaises(AnhurError) as refused:
                    await memory.get_acervo_page(doc_key, page_number, variant)
                self.assertEqual(refused.exception.kind, AnhurError.KIND_INVALID_REQUEST)
        self.assertEqual(self.seen, [], "a refused call must not reach the server")


if __name__ == "__main__":
    unittest.main()
