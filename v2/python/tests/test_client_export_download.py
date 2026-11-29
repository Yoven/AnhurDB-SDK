"""``download_export``: streaming, Range resume and refusals against the fake."""

import os
import random

import pytest

from anhurdb import AnhurClientAPIError, ClientAPI
from anhurdb.client.exceptions import AnhurConnectionError, AnhurQueryError
from client_export_fake import FakeExportServer


pytestmark = pytest.mark.anyio


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.fixture
async def fake():
    server = await FakeExportServer().start()
    server.download_bytes = random.Random(7).randbytes(3 << 20)  # deterministic, incompressible
    yield server
    await server.stop()


def _api(fake: FakeExportServer) -> ClientAPI:
    return ClientAPI("client_key_secret", url=fake.base_url)


def _read(path: str) -> bytes:
    with open(path, "rb") as handle:
        return handle.read()


async def test_streams_to_disk_without_partial_leftover(fake, tmp_path):
    destination = str(tmp_path / "out.anhur")
    async with _api(fake) as api:
        download = await api.download_export("job-1", destination)
    assert _read(destination) == fake.download_bytes
    assert (download.path, download.bytes, download.resumed_from) == (destination, len(fake.download_bytes), 0)
    assert not os.path.exists(destination + ".partial")
    sent = fake.requests[0]
    assert (sent["method"], sent["path"], sent["api_key"], fake.range_headers[0]) == (
        "GET", "/api/v1/client/export/job-1/download", "client_key_secret", None)


async def test_resumes_from_partial_with_range(fake, tmp_path):
    destination = str(tmp_path / "out.anhur")
    on_disk = (1 << 20) + 17
    with open(destination + ".partial", "wb") as handle:
        handle.write(fake.download_bytes[:on_disk])
    async with _api(fake) as api:
        download = await api.download_export("job-1", destination)
    assert fake.range_headers[0] == f"bytes={on_disk}-"
    assert _read(destination) == fake.download_bytes and download.resumed_from == on_disk


async def test_interrupted_then_resumed(fake, tmp_path):
    fake.download_mode = "abort-after:1000000"
    destination = str(tmp_path / "out.anhur")
    async with _api(fake) as api:
        with pytest.raises(AnhurConnectionError):
            await api.download_export("job-1", destination)
        partial_size = os.path.getsize(destination + ".partial")
        assert 0 < partial_size < len(fake.download_bytes)
        assert not os.path.exists(destination)
        await api.download_export("job-1", destination)
    assert _read(destination) == fake.download_bytes
    assert fake.range_headers[1] == f"bytes={partial_size}-"


async def test_server_ignoring_range_restarts_from_zero(fake, tmp_path):
    fake.download_mode = "ignore-range"
    destination = str(tmp_path / "out.anhur")
    with open(destination + ".partial", "wb") as handle:
        handle.write(b"stale-garbage")
    async with _api(fake) as api:
        download = await api.download_export("job-1", destination)
    assert download.resumed_from == 0 and _read(destination) == fake.download_bytes


async def test_416_complete_partial_is_promoted_and_stale_one_is_refetched(fake, tmp_path):
    complete, stale = str(tmp_path / "complete.anhur"), str(tmp_path / "stale.anhur")
    with open(complete + ".partial", "wb") as handle:
        handle.write(fake.download_bytes)
    with open(stale + ".partial", "wb") as handle:
        handle.write(fake.download_bytes + b"\x01\x02\x03")
    async with _api(fake) as api:
        await api.download_export("job-1", complete)
        await api.download_export("job-1", stale)
    assert _read(complete) == fake.download_bytes and _read(stale) == fake.download_bytes


async def test_refusal_creates_no_file_and_bad_input_is_local(fake, tmp_path):
    fake.download_refusal = "job is running"
    destination = str(tmp_path / "out.anhur")
    async with _api(fake) as api:
        with pytest.raises(AnhurClientAPIError) as raised:
            await api.download_export("job-1", destination)
        assert (raised.value.status_code, raised.value.code) == (409, "export_not_ready")
        with pytest.raises(AnhurQueryError):
            await api.download_export("job-1", "")
    assert not os.path.exists(destination) and not os.path.exists(destination + ".partial")
