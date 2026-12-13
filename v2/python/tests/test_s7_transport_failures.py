"""S7 sweep (2026-12-13): failures AFTER the request left, against local servers.

Covers F02 (a caller's ``asyncio`` cancellation propagates untouched — never a
timeout, never wrapped), F09 (a body that stalls or resets after the headers is
a typed timeout/transport error, an oversized body is kind ``server``) and F15
(``from_client_key`` mints through the client-key transport: typed refusals,
typed timeouts, the caller's timeout honoured).

Junior Tip [why raw sockets for the body cases]: aiohttp's own server always
finishes a response it started. A stall or a reset MID-BODY needs a server that
writes the headers and then misbehaves, which only a raw ``asyncio`` server can.
"""

import asyncio
from typing import Awaitable, Callable, Tuple

import pytest
from aiohttp import web

from anhurdb import Memory
from anhurdb.client.client_key_errors import AnhurClientAPIError, AnhurClientAPIResponseError
from anhurdb.client.connection import HTTPConnection
from anhurdb.client.connection_guards import read_capped_body
from anhurdb.client.exceptions import AnhurConnectionError, AnhurError

PARTIAL_HEADERS = (
    b"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n"
    b"Content-Length: 1000\r\n\r\n{\"records\": ["
)

RawHandler = Callable[[asyncio.StreamReader, asyncio.StreamWriter], Awaitable[None]]


async def _raw_server(handler: RawHandler) -> Tuple[asyncio.AbstractServer, str]:
    """A TCP server that runs ``handler`` once the request line has arrived."""

    async def on_connection(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        await reader.readuntil(b"\r\n\r\n")
        await handler(reader, writer)

    server = await asyncio.start_server(on_connection, "127.0.0.1", 0)
    port = server.sockets[0].getsockname()[1]
    return server, f"http://127.0.0.1:{port}"


async def _stall_after_headers(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
    writer.write(PARTIAL_HEADERS)
    await writer.drain()
    await asyncio.sleep(30)


async def _reset_after_headers(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
    writer.write(PARTIAL_HEADERS)
    await writer.drain()
    writer.transport.abort()


async def test_body_stall_after_headers_is_a_typed_timeout() -> None:
    server, base_url = await _raw_server(_stall_after_headers)
    connection = HTTPConnection(base_url=base_url, api_key="k", timeout=1)
    await connection.connect()
    try:
        with pytest.raises(AnhurConnectionError) as raised:
            await connection.get("/api/v1/records")
        assert raised.value.kind == AnhurError.KIND_TIMEOUT and raised.value.retryable is True
    finally:
        await connection.close()
        server.close()


async def test_body_reset_after_headers_is_a_typed_transport_error() -> None:
    server, base_url = await _raw_server(_reset_after_headers)
    connection = HTTPConnection(base_url=base_url, api_key="k", timeout=5)
    await connection.connect()
    try:
        with pytest.raises(AnhurConnectionError) as raised:
            await connection.get("/api/v1/records")
        assert raised.value.kind == AnhurError.KIND_TRANSPORT
        assert str(raised.value).startswith("Failed to connect to AnhurDB: ")
    finally:
        await connection.close()
        server.close()


async def test_oversized_body_is_kind_server_not_transport() -> None:
    class OversizedStream:
        """Yields 64 KiB chunks forever; the cap must stop it."""

        async def read(self, chunk_size: int) -> bytes:
            return b"x" * chunk_size

    class OversizedResponse:
        content = OversizedStream()

    with pytest.raises(AnhurError) as raised:
        await read_capped_body(OversizedResponse(), 100_000)
    assert raised.value.kind == AnhurError.KIND_SERVER


async def test_caller_cancellation_propagates_untouched() -> None:
    server, base_url = await _raw_server(_stall_after_headers)
    connection = HTTPConnection(base_url=base_url, api_key="k", timeout=30)
    await connection.connect()
    try:
        request_task = asyncio.ensure_future(connection.get("/api/v1/records"))
        await asyncio.sleep(0.3)
        request_task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await request_task
    finally:
        await connection.close()
        server.close()


async def _client_api_server(handler: Callable[[web.Request], Awaitable[web.StreamResponse]]) -> Tuple[web.AppRunner, str]:
    application = web.Application()
    application.router.add_post("/api/v1/client/impersonate", handler)
    runner = web.AppRunner(application)
    await runner.setup()
    site = web.TCPSite(runner, "127.0.0.1", 0)
    await site.start()
    port = site._server.sockets[0].getsockname()[1]  # type: ignore[union-attr]
    return runner, f"http://127.0.0.1:{port}"


async def test_from_client_key_refusal_keeps_status_and_code() -> None:
    async def refuse(request: web.Request) -> web.Response:
        return web.json_response({"error": "invalid or inactive API key"}, status=401)

    runner, base_url = await _client_api_server(refuse)
    try:
        with pytest.raises(AnhurClientAPIError) as raised:
            await Memory.from_client_key("anhur_ck", "tenant-a", url=base_url)
        assert raised.value.status_code == 401
        assert raised.value.kind == AnhurError.KIND_AUTH and raised.value.retryable is False
        assert raised.value.code == "invalid or inactive API key"
    finally:
        await runner.cleanup()


async def test_from_client_key_honours_the_callers_timeout() -> None:
    async def stall(request: web.Request) -> web.Response:
        await asyncio.sleep(5)
        return web.json_response({})

    runner, base_url = await _client_api_server(stall)
    try:
        started = asyncio.get_running_loop().time()
        with pytest.raises(AnhurConnectionError) as raised:
            await Memory.from_client_key("anhur_ck", "tenant-a", url=base_url, timeout=0.5)
        assert raised.value.kind == AnhurError.KIND_TIMEOUT
        assert asyncio.get_running_loop().time() - started < 3, "the mint ignored timeout="
    finally:
        await runner.cleanup()


async def test_from_client_key_non_json_answer_is_typed() -> None:
    async def not_json(request: web.Request) -> web.Response:
        return web.Response(text="<html>proxy</html>", content_type="text/html")

    runner, base_url = await _client_api_server(not_json)
    try:
        with pytest.raises(AnhurClientAPIResponseError):
            await Memory.from_client_key("anhur_ck", "tenant-a", url=base_url)
    finally:
        await runner.cleanup()


async def test_from_client_key_success_installs_the_minted_key() -> None:
    async def mint(request: web.Request) -> web.Response:
        body = await request.json()
        assert body["tenant_id"] == "tenant-a" and body["expires_in"] == 3600
        return web.json_response({
            "api_key": "anhur_minted", "key_id": "kid-1", "tenant_id": "tenant-a",
            "expires_in": 3600, "expires_at": "2099-01-01T00:00:00Z",
        })

    runner, base_url = await _client_api_server(mint)
    try:
        memory = await Memory.from_client_key("anhur_ck", "tenant-a", url=base_url, timeout=7)
        assert memory._connection.api_key == "anhur_minted"
        assert memory._connection.request_timeout == 7
        assert memory._impersonate_expires_at is not None and memory._impersonate_expires_at.year == 2099
    finally:
        await runner.cleanup()
