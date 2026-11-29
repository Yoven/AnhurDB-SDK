"""ClientAPI export (create/status/wait) against ``client_export_fake.py``.
Same cases as Go ``client_key_export_test.go`` and TypeScript
``src/test/client_key_export.test.ts``."""

import json
import logging
from datetime import datetime, timezone

import pytest
from aiohttp import web

from anhurdb import AnhurClientAPIError, AnhurExportWaitTimeout, ClientAPI, ExportRequest
from anhurdb.client.client_key_errors import AnhurClientAPIResponseError
from anhurdb.client.exceptions import AnhurError, AnhurQueryError
from client_export_fake import EDGE_KEY, FakeExportServer, succeeded_status


pytestmark = pytest.mark.anyio


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.fixture
async def fake():
    server = await FakeExportServer().start()
    yield server
    await server.stop()


def _api(fake: FakeExportServer) -> ClientAPI:
    return ClientAPI("client_key_secret", url=fake.base_url)


def _all_text(error: BaseException) -> str:
    """Every string reachable from an exception: str, repr, args and the whole chain."""
    parts = []
    seen = set()
    current = error
    while current is not None and id(current) not in seen:
        seen.add(id(current))
        parts += [str(current), repr(current), repr(current.args), repr(vars(current))]
        current = current.__cause__ or current.__context__
    return "\n".join(parts)


async def test_package_body_has_no_format_and_no_edge_key(fake):
    async with _api(fake) as api:
        job_id = await api.create_export(ExportRequest(scope="client", recipients=["age1abc", "age1def"]))
    assert job_id == "job-1"
    sent = fake.requests[0]
    assert (sent["method"], sent["path"], sent["api_key"], sent["has_tenant_header"]) == (
        "POST", "/api/v1/client/export", "client_key_secret", False)
    assert sent["body"] == {"scope": "client", "recipients": ["age1abc", "age1def"]}


async def test_plaintext_tenant_body(fake):
    async with _api(fake) as api:
        await api.create_export(ExportRequest(scope="tenant", tenant_id="geral", plaintext=True, format="package"))
    assert fake.requests[0]["body"] == {"scope": "tenant", "tenant_id": "geral", "plaintext": True}


async def test_edge_body(fake):
    async with _api(fake) as api:
        await api.create_export(ExportRequest(scope="tenant", tenant_id="geral", edge_key=EDGE_KEY))
    assert fake.requests[0]["body"] == {"scope": "tenant", "tenant_id": "geral", "format": "edge", "edge_key": EDGE_KEY}


@pytest.mark.parametrize("request_kwargs", [
    {"scope": "client", "edge_key": "k" * 15},
    {"scope": "client", "edge_key": "k" * 257},
    {"scope": "client", "edge_key": EDGE_KEY, "recipients": ["age1abc"]},
    {"scope": "client", "edge_key": EDGE_KEY, "plaintext": True},
    {"scope": "client", "format": "edge"},
    {"scope": "client", "format": "package", "edge_key": EDGE_KEY},
    {"scope": "tenant", "edge_key": EDGE_KEY},
    {"scope": "client", "tenant_id": "geral", "plaintext": True},
    {"scope": "everything", "plaintext": True},
    {"scope": "client", "format": "zip", "plaintext": True},
], ids=["short", "long", "recipients", "plaintext", "edge-no-key", "package-with-key", "tenant-no-id",
        "client-with-tenant", "bad-scope", "bad-format"])
async def test_local_validation_sends_nothing(fake, request_kwargs):
    async with _api(fake) as api:
        with pytest.raises(AnhurQueryError) as raised:
            await api.create_export(ExportRequest(**request_kwargs))
    assert raised.value.status_code == 400 and raised.value.kind == AnhurError.KIND_INVALID_REQUEST
    assert not raised.value.retryable
    assert fake.requests == []
    if request_kwargs.get("edge_key"):
        assert request_kwargs["edge_key"] not in _all_text(raised.value)


async def test_edge_key_length_boundaries_are_accepted(fake):
    async with _api(fake) as api:
        for length in (16, 256):
            await api.create_export(ExportRequest(scope="client", edge_key="k" * length))
    assert len(fake.requests) == 2


@pytest.mark.parametrize("status,body,retry_after,code,kind,expected_retry_after", [
    (409, {"error": "export_in_progress", "detail": "x"}, None, "export_in_progress", "conflict", None),
    (410, {"error": "export_expired"}, None, "export_expired", "invalid_request", None),
    (503, {"error": "export_busy", "detail": "max 2"}, "60", "export_busy", "unavailable", 60.0),
    (507, {"error": "insufficient_storage"}, None, "insufficient_storage", "server", None),
    (403, {"error": "admin_scope_required"}, None, "admin_scope_required", "auth", None),
    (404, {"error": "tenant_not_found"}, None, "tenant_not_found", "not_found", None),
    (400, {"error": "invalid_edge_key"}, None, "invalid_edge_key", "invalid_request", None),
    (503, {"error": "export_busy"}, "Fri, 01 Jan 2027 00:00:00 GMT", "export_busy", "unavailable", None),
])
async def test_error_mapping(fake, status, body, retry_after, code, kind, expected_retry_after):
    headers = {"Retry-After": retry_after} if retry_after else {}
    fake.create_answer = web.json_response(body, status=status, headers=headers)
    async with _api(fake) as api:
        with pytest.raises(AnhurClientAPIError) as raised:
            await api.create_export(ExportRequest(scope="client", plaintext=True))
    error = raised.value
    assert (error.status_code, error.code, error.kind, error.retry_after) == (status, code, kind, expected_retry_after)
    assert error.retryable == (kind in ("unavailable", "server"))


async def test_edge_key_never_in_exception_text_even_when_server_echoes_it(fake):
    request = ExportRequest(scope="client", edge_key=EDGE_KEY)
    for answer in (
        web.json_response({"error": "invalid_edge_key", "detail": f"bad {EDGE_KEY}"}, status=400),
        web.Response(text=f"oops {EDGE_KEY}", status=500),
    ):
        fake.create_answer = answer
        async with _api(fake) as api:
            with pytest.raises(AnhurClientAPIError) as raised:
                await api.create_export(request)
        assert EDGE_KEY not in _all_text(raised.value)
    assert EDGE_KEY not in repr(request) and EDGE_KEY not in str(request)
    logging.getLogger("t").debug("%r", request)  # must not raise nor print the key


async def test_status_decodes_every_field(fake):
    fake.status_sequence = [succeeded_status(1234)]
    async with _api(fake) as api:
        status = await api.export_status("job-1")
    assert fake.requests[0]["path"] == "/api/v1/client/export/job-1"
    assert (status.job_id, status.status, status.size_bytes, status.manifest_sha256, status.format, status.scope,
            status.plaintext, status.is_terminal, status.download_url) == (
        "job-1", "succeeded", 1234, "ab12", "package", "client", False, True, "/api/v1/client/export/job-1/download")
    assert status.expires_at == datetime(2026, 12, 2, 10, 0, tzinfo=timezone.utc)


async def test_failed_status_and_bad_answers(fake):
    async with _api(fake) as api:
        fake.status_sequence = [{"job_id": "job-1", "status": "failed", "error": "disk full"}]
        status = await api.export_status("job-1")
        assert (status.error, status.is_terminal, status.expires_at) == ("disk full", True, None)
        for bad in ({"job_id": "job-1"}, {"job_id": "job-1", "status": "running", "expires_at": "yesterday"}):
            fake.status_sequence = [bad]
            with pytest.raises(AnhurClientAPIResponseError) as raised:
                await api.export_status("job-1")
            assert raised.value.code == "unexpected_response"
        with pytest.raises(AnhurQueryError):
            await api.export_status(" ")


async def test_wait_polls_until_terminal(fake):
    fake.status_sequence = [{"job_id": "job-1", "status": "queued"}, {"job_id": "job-1", "status": "running"}, succeeded_status(10)]
    async with _api(fake) as api:
        status = await api.wait_for_export("job-1", interval=0.001, timeout=5)
    assert status.status == "succeeded" and len(fake.requests) == 3


async def test_wait_returns_failed_and_times_out_quickly(fake):
    import time
    async with _api(fake) as api:
        fake.status_sequence = [{"job_id": "job-1", "status": "failed", "error": "boom"}]
        status = await api.wait_for_export("job-1", interval=0.001)
        assert (status.status, status.error) == ("failed", "boom")
        fake.status_sequence = [{"job_id": "job-1", "status": "running"}]
        started = time.monotonic()
        with pytest.raises(AnhurExportWaitTimeout):
            await api.wait_for_export("job-1", interval=3600, timeout=0.05)
        assert time.monotonic() - started < 5, "the sleep must be clamped to the deadline"
