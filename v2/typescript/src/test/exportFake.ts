/**
 * An in-process fake of the export routes (node:http).
 *
 * Shapes follow AnhurDB `docs/API_CLIENT_EXPORT.md` and `server/handler/client_export*.go`:
 *
 *   POST /api/v1/client/export                    202 {"job_id"} or {"error","detail"}
 *   GET  /api/v1/client/export/{job_id}           status JSON
 *   GET  /api/v1/client/export/{job_id}/download  bytes; Range -> 206 / 416
 */

import { createServer, type IncomingMessage, type Server, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";

export const EDGE_KEY = "sealed-edge-key-0123456789";

type Json = Record<string, unknown>;

export interface RecordedRequest {
  method: string;
  path: string;
  rawBody: string;
  body: Json;
  apiKey: string | undefined;
  hasTenantHeader: boolean;
  range: string | undefined;
}

/** A fixed answer for POST /export. */
export interface CreateAnswer {
  status: number;
  body: string;
  headers?: Record<string, string>;
}

export class FakeExportServer {
  readonly requests: RecordedRequest[] = [];
  createAnswer?: CreateAnswer;
  statusSequence: Json[] = [];
  statusCalls = 0;
  downloadBytes: Buffer = Buffer.alloc(0);
  /** "" = honour Range; "ignore-range" = always 200; "abort-after:<n>" = cut the first request. */
  downloadMode = "";
  downloadCalls = 0;
  downloadRefusal?: string;
  baseUrl = "";
  private server?: Server;

  async start(): Promise<FakeExportServer> {
    this.server = createServer((request, response) => {
      void this.handle(request, response);
    });
    await new Promise<void>((resolve) => this.server!.listen(0, "127.0.0.1", resolve));
    this.baseUrl = `http://127.0.0.1:${(this.server.address() as AddressInfo).port}`;
    return this;
  }

  async stop(): Promise<void> {
    this.server?.closeAllConnections();
    await new Promise<void>((resolve) => this.server?.close(() => resolve()));
  }

  private async handle(request: IncomingMessage, response: ServerResponse): Promise<void> {
    const chunks: Buffer[] = [];
    for await (const chunk of request) chunks.push(chunk as Buffer);
    const rawBody = Buffer.concat(chunks).toString("utf8");
    let body: Json = {};
    try {
      body = rawBody ? (JSON.parse(rawBody) as Json) : {};
    } catch {
      body = {};
    }
    const path = new URL(request.url ?? "/", "http://fake").pathname;
    this.requests.push({
      method: request.method ?? "", path, rawBody, body,
      apiKey: request.headers["x-api-key"] as string | undefined,
      hasTenantHeader: request.headers["x-tenant-id"] !== undefined,
      range: request.headers.range,
    });
    if (request.method === "POST" && path === "/api/v1/client/export") return this.create(response);
    if (request.method === "GET" && path.endsWith("/download")) return this.download(request, response);
    if (request.method === "GET" && path.startsWith("/api/v1/client/export/")) return this.status(response);
    response.writeHead(404, { "Content-Type": "application/json" }).end(JSON.stringify({ error: "not_found" }));
  }

  private create(response: ServerResponse): void {
    if (this.createAnswer) {
      response.writeHead(this.createAnswer.status, { "Content-Type": "application/json", ...this.createAnswer.headers });
      response.end(this.createAnswer.body);
      return;
    }
    response.writeHead(202, { "Content-Type": "application/json" });
    response.end(JSON.stringify({ job_id: "job-1", status: "queued", status_url: "/x" }));
  }

  private status(response: ServerResponse): void {
    const index = Math.min(this.statusCalls, this.statusSequence.length - 1);
    this.statusCalls++;
    response.writeHead(200, { "Content-Type": "application/json" });
    response.end(JSON.stringify(this.statusSequence[index]));
  }

  private download(request: IncomingMessage, response: ServerResponse): void {
    this.downloadCalls++;
    const data = this.downloadBytes;
    if (this.downloadRefusal !== undefined) {
      response.writeHead(409, { "Content-Type": "application/json" });
      response.end(JSON.stringify({ error: "export_not_ready", detail: this.downloadRefusal }));
      return;
    }
    if (this.downloadMode.startsWith("abort-after:") && this.downloadCalls === 1) {
      const cutAt = Number(this.downloadMode.split(":")[1]);
      response.writeHead(200, { "Content-Length": data.length, "Content-Type": "application/octet-stream" });
      response.write(data.subarray(0, cutAt), () => request.socket.destroy());
      return;
    }
    const rangeHeader = this.downloadMode === "ignore-range" ? undefined : request.headers.range;
    if (rangeHeader === undefined) {
      response.writeHead(200, { "Content-Length": data.length, "Content-Type": "application/octet-stream" });
      response.end(data);
      return;
    }
    const start = Number(rangeHeader.split("=")[1].replace(/-$/, ""));
    if (start >= data.length) {
      response.writeHead(416, { "Content-Range": `bytes */${data.length}` }).end();
      return;
    }
    response.writeHead(206, {
      "Content-Length": data.length - start,
      "Content-Range": `bytes ${start}-${data.length - 1}/${data.length}`,
      "Content-Type": "application/octet-stream",
    });
    response.end(data.subarray(start));
  }
}

export async function withExportFake(body: (fake: FakeExportServer) => Promise<void>): Promise<void> {
  const fake = await new FakeExportServer().start();
  try {
    await body(fake);
  } finally {
    await fake.stop();
  }
}

export function succeededStatus(sizeBytes: number): Json {
  return {
    job_id: "job-1", status: "succeeded", scope: "client", format: "package", plaintext: false,
    created_at: "2026-11-29T10:00:00Z", size_bytes: sizeBytes, manifest_sha256: "ab12",
    expires_at: "2026-12-02T10:00:00Z", download_url: "/api/v1/client/export/job-1/download",
  };
}
