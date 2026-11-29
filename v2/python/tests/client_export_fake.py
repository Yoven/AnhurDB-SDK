"""An in-process fake of the export routes (aiohttp).

Shapes follow AnhurDB ``docs/API_CLIENT_EXPORT.md`` and ``server/handler/client_export*.go``:

    POST /api/v1/client/export                    202 {"job_id"} or {"error","detail"}
    GET  /api/v1/client/export/{job_id}           status JSON
    GET  /api/v1/client/export/{job_id}/download  bytes; Range -> 206 / 416
"""

import json
from typing import Any, Dict, List, Optional

from aiohttp import web

EDGE_KEY = "sealed-edge-key-0123456789"


class FakeExportServer:
    def __init__(self) -> None:
        self.requests: List[Dict[str, Any]] = []
        self.range_headers: List[Optional[str]] = []
        self.create_answer: Optional[web.Response] = None
        self.status_sequence: List[Dict[str, Any]] = []
        self.status_calls = 0
        self.download_bytes = b""
        # "" = honour Range; "ignore-range" = always 200; "abort-after:<n>" = cut the first request.
        self.download_mode = ""
        self.download_calls = 0
        self.download_refusal: Optional[str] = None
        self._runner: Optional[web.AppRunner] = None
        self.base_url = ""

    async def start(self) -> "FakeExportServer":
        app = web.Application(middlewares=[self._record])
        base = "/api/v1/client/export"
        app.router.add_post(base, self._create)
        app.router.add_get(base + "/{job_id}", self._status)
        app.router.add_get(base + "/{job_id}/download", self._download)
        self._runner = web.AppRunner(app)
        await self._runner.setup()
        site = web.TCPSite(self._runner, "127.0.0.1", 0)
        await site.start()
        self.base_url = f"http://127.0.0.1:{site._server.sockets[0].getsockname()[1]}"  # type: ignore[union-attr]
        return self

    async def stop(self) -> None:
        if self._runner is not None:
            await self._runner.cleanup()

    @web.middleware
    async def _record(self, request: web.Request, handler: Any) -> web.StreamResponse:
        raw_body = await request.text()
        try:
            decoded = json.loads(raw_body) if raw_body else {}
        except ValueError:
            decoded = {}
        self.requests.append({
            "method": request.method, "path": request.path, "body": decoded, "raw_body": raw_body,
            "api_key": request.headers.get("X-API-Key"), "has_tenant_header": "X-Tenant-ID" in request.headers,
        })
        self.range_headers.append(request.headers.get("Range"))
        return await handler(request)

    async def _create(self, request: web.Request) -> web.Response:
        if self.create_answer is not None:
            return self.create_answer
        return web.json_response({"job_id": "job-1", "status": "queued", "status_url": "/x"}, status=202)

    async def _status(self, request: web.Request) -> web.Response:
        index = min(self.status_calls, len(self.status_sequence) - 1)
        self.status_calls += 1
        return web.json_response(self.status_sequence[index])

    async def _download(self, request: web.Request) -> web.StreamResponse:
        self.download_calls += 1
        data = self.download_bytes
        if self.download_refusal is not None:
            return web.json_response({"error": "export_not_ready", "detail": self.download_refusal}, status=409)
        range_header = request.headers.get("Range")
        if self.download_mode == "ignore-range" or not range_header:
            range_header = None
        if self.download_mode.startswith("abort-after:") and self.download_calls == 1:
            cut_at = int(self.download_mode.split(":")[1])
            response = web.StreamResponse(status=200, headers={"Content-Length": str(len(data))})
            await response.prepare(request)
            await response.write(data[:cut_at])
            request.transport.close()  # type: ignore[union-attr]
            return response
        if range_header is None:
            return web.Response(body=data, content_type="application/octet-stream")
        start = int(range_header.split("=")[1].rstrip("-"))
        if start >= len(data):
            return web.Response(status=416, headers={"Content-Range": f"bytes */{len(data)}"})
        return web.Response(
            status=206, body=data[start:], content_type="application/octet-stream",
            headers={"Content-Range": f"bytes {start}-{len(data) - 1}/{len(data)}"},
        )


def succeeded_status(size_bytes: int) -> Dict[str, Any]:
    return {
        "job_id": "job-1", "status": "succeeded", "scope": "client", "format": "package", "plaintext": False,
        "created_at": "2026-11-29T10:00:00Z", "size_bytes": size_bytes, "manifest_sha256": "ab12",
        "expires_at": "2026-12-02T10:00:00Z", "download_url": "/api/v1/client/export/job-1/download",
    }
