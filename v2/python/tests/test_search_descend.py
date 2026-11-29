"""ADR-0041: ``descend`` on the Python SDK.

The knob must reach the wire only when set (omit-unless-set, like every other knob), and the
descent fields (``path`` per hit, ``index`` per response, ``retrieval.descend_used``) must
decode. A flat hit and a response without a pyramid keep ``None`` (key absent), so "the server
sent nothing" is never collapsed into "an empty path".
"""

import os
import sys
import unittest

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), "..")))

from aiohttp import web
from aiohttp.test_utils import AioHTTPTestCase, unittest_run_loop

from anhurdb.client import Memory, _parse_search_response
from anhurdb.client.session_filter import sessions_all
from anhurdb.models import PathNode

DESCENDED = {
    "results": [
        {"record": {"id": 7, "uuid": "s", "type": "file"}, "similarity": 0.4,
         "path": [{"id": 3, "type": "hub", "summary": "h"}, {"id": 5, "type": "document", "summary": "d"}]},
        {"record": {"id": 8, "uuid": "s", "type": "fact"}, "similarity": 0.9},
    ],
    "index": [{"id": 3, "type": "hub", "summary": "h"}],
    "retrieval": {"mode": "balanced", "descend_used": True},
}


async def handle_search(request):
    request.app.setdefault("captured_payloads", []).append(await request.json())
    return web.json_response(request.app["reply"])


def make_app(reply):
    app = web.Application()
    app["reply"] = reply
    app.router.add_post("/api/v1/search", handle_search)
    return app


class TestDescendOnTheWire(AioHTTPTestCase):
    async def get_application(self):
        return make_app({"results": []})

    @unittest_run_loop
    async def test_descend_is_omitted_unless_set(self):
        url = f"http://localhost:{self.server.port}"
        async with Memory(api_key="k", url=url, user_id="u") as mem:
            await mem.search("q", sessions_all())
            await mem.search("q", sessions_all(), descend=False)
            await mem.search("q", sessions_all(), descend=True)
            await mem.search_with_retrieval("q", sessions_all(), descend=True)
        sent = self.app["captured_payloads"]
        self.assertNotIn("descend", sent[0])
        self.assertNotIn("descend", sent[1])
        self.assertIs(sent[2]["descend"], True)
        self.assertIs(sent[3]["descend"], True)


class TestDescendParsing(unittest.TestCase):
    def test_path_index_and_descend_used_decode(self):
        response = _parse_search_response(DESCENDED)
        self.assertEqual([step.type for step in response.results[0].path], ["hub", "document"])
        self.assertIsInstance(response.results[0].path[0], PathNode)
        self.assertIsNone(response.results[1].path)  # a flat hit has no path key
        self.assertEqual([node.id for node in response.index], [3])
        self.assertTrue(response.retrieval.descend_used)

    def test_absent_keys_stay_none_and_false(self):
        response = _parse_search_response({"results": [{"record": {"id": 1, "uuid": "s", "type": "fact"}}],
                                           "retrieval": {"mode": "balanced"}})
        self.assertIsNone(response.index)
        self.assertIsNone(response.results[0].path)
        self.assertFalse(response.retrieval.descend_used)


if __name__ == "__main__":
    unittest.main()
