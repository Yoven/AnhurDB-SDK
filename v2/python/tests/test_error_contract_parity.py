"""Cross-SDK error-classification contract (S7, 2026-12-13).

Loads the shared fixture ``v2/scripts/parity/error_cases.json`` — the same file
the Go and TypeScript parity tests load — and feeds every case through the
SDK's REAL answer-to-error path: the JSON round trip (``HTTPConnection.get``)
and the multipart upload (``post_multipart``), each against a local aiohttp
server that answers with the case's status, headers and body.

Junior Tip [why a live local server and not the classifier alone]: a test that
calls the classifier function proves the function; it does not prove the
transport calls it. The 2026-11-27 audit found exactly that gap (the upload
path had its own, drifted copy of the status ladder). Driving both request
shapes end to end is what makes this a contract test.
"""

import json
from pathlib import Path
from typing import Any, Dict, List

import pytest
from aiohttp import web

from anhurdb.client.connection import HTTPConnection
from anhurdb.client.exceptions import AnhurError

FIXTURE_PATH = Path(__file__).resolve().parents[2] / "scripts" / "parity" / "error_cases.json"


def _load_cases() -> List[Dict[str, Any]]:
    """Read the shared fixture; a missing file fails loudly, never skips."""
    with FIXTURE_PATH.open(encoding="utf-8") as fixture_file:
        cases = json.load(fixture_file)["cases"]
    assert cases, "the shared error fixture has no cases"
    return cases


CASES = _load_cases()


async def _serve_case(case: Dict[str, Any]) -> tuple:
    """Start a server that answers EVERY request with the case's response."""

    async def answer(request: web.Request) -> web.Response:
        await request.read()
        return web.Response(
            status=case["status"],
            headers=case["headers"],
            text=json.dumps(case["body"]),
            content_type="application/json",
        )

    application = web.Application()
    application.router.add_route("*", "/{tail:.*}", answer)
    runner = web.AppRunner(application)
    await runner.setup()
    site = web.TCPSite(runner, "127.0.0.1", 0)
    await site.start()
    port = site._server.sockets[0].getsockname()[1]  # type: ignore[union-attr]
    return runner, f"http://127.0.0.1:{port}"


def _assert_expected(error: AnhurError, expected: Dict[str, Any], case_name: str) -> None:
    """Compare kind, retryable, status and (when given) code."""
    assert error.kind == expected["kind"], case_name
    assert error.retryable is expected["retryable"], case_name
    assert error.status_code == expected["status"], case_name
    if "code" in expected:
        assert error.code == expected["code"], case_name
    assert str(error) != "", case_name


@pytest.mark.parametrize("case", CASES, ids=[case["name"] for case in CASES])
async def test_json_round_trip_follows_the_shared_contract(case: Dict[str, Any]) -> None:
    runner, base_url = await _serve_case(case)
    connection = HTTPConnection(base_url=base_url, api_key="k")
    await connection.connect()
    try:
        with pytest.raises(AnhurError) as raised:
            await connection.get("/api/v1/records/7/content", params={"scope": "sessions"})
        _assert_expected(raised.value, case["expect"], case["name"])
        # The query string never reaches a message (it can carry filter values).
        assert "scope=sessions" not in str(raised.value)
    finally:
        await connection.close()
        await runner.cleanup()


@pytest.mark.parametrize("case", CASES, ids=[case["name"] for case in CASES])
async def test_multipart_upload_follows_the_shared_contract(case: Dict[str, Any]) -> None:
    runner, base_url = await _serve_case(case)
    connection = HTTPConnection(base_url=base_url, api_key="k")
    await connection.connect()
    try:
        with pytest.raises(AnhurError) as raised:
            await connection.post_multipart("/api/v1/upload", "file", b"x", "a.txt")
        _assert_expected(raised.value, case["expect"], case["name"])
    finally:
        await connection.close()
        await runner.cleanup()


async def test_content_integrity_message_names_the_path_without_query() -> None:
    """The message is pinned across SDKs: ``... (HTTP 500): <path>``."""
    integrity_case = next(case for case in CASES if case["name"] == "content_integrity_is_permanent")
    runner, base_url = await _serve_case(integrity_case)
    connection = HTTPConnection(base_url=base_url, api_key="k")
    await connection.connect()
    try:
        with pytest.raises(AnhurError) as raised:
            await connection.get("/api/v1/records/7/content", params={"scope": "sessions"})
        assert str(raised.value) == (
            "Content failed integrity verification (HTTP 500): /api/v1/records/7/content"
        )
    finally:
        await connection.close()
        await runner.cleanup()
