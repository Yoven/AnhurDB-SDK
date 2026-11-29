/**
 * ClientAPI export (create/status/wait) against the node:http fake in
 * `exportFake.ts`. Same cases as Go `client_key_export_test.go` and Python
 * `tests/test_client_export.py`.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { inspect } from "node:util";
import { ClientAPI } from "../clientKeyApi.js";
import { AnhurClientAPIError, AnhurClientAPIResponseError } from "../clientKeyErrors.js";
import { AnhurExportWaitTimeout, AnhurQueryError } from "../errors.js";
import { newExportRequest, type ExportRequest } from "../clientKeyExportTypes.js";
import { EDGE_KEY, succeededStatus, withExportFake, type FakeExportServer } from "./exportFake.js";

function apiFor(fake: FakeExportServer): ClientAPI {
  return new ClientAPI({ clientKey: "client_key_secret", url: fake.baseUrl });
}

/** Every string reachable from an error: message, stack, own properties and the cause chain. */
function allText(error: unknown): string {
  const parts: string[] = [];
  let current: unknown = error;
  for (let depth = 0; depth < 5 && current instanceof Error; depth++) {
    parts.push(current.message, current.stack ?? "", inspect(current, { depth: 3 }), JSON.stringify(current));
    current = current.cause;
  }
  return parts.join("\n");
}

describe("createExport wire contract", () => {
  it("package body has no format and no edge_key", () =>
    withExportFake(async (fake) => {
      const jobId = await apiFor(fake).createExport({ scope: "client", recipients: ["age1abc", "age1def"] });
      assert.equal(jobId, "job-1");
      const sent = fake.requests[0];
      assert.equal(sent.method, "POST");
      assert.equal(sent.path, "/api/v1/client/export");
      assert.equal(sent.apiKey, "client_key_secret");
      assert.equal(sent.hasTenantHeader, false);
      assert.deepEqual(sent.body, { scope: "client", recipients: ["age1abc", "age1def"] });
    }));

  it("plaintext tenant body", () =>
    withExportFake(async (fake) => {
      await apiFor(fake).createExport({ scope: "tenant", tenantId: "geral", plaintext: true, format: "package" });
      assert.deepEqual(fake.requests[0].body, { scope: "tenant", tenant_id: "geral", plaintext: true });
    }));

  it("edge body", () =>
    withExportFake(async (fake) => {
      await apiFor(fake).createExport({ scope: "tenant", tenantId: "geral", edgeKey: EDGE_KEY });
      assert.deepEqual(fake.requests[0].body, { scope: "tenant", tenant_id: "geral", format: "edge", edge_key: EDGE_KEY });
    }));
});

describe("createExport local validation", () => {
  const cases: Record<string, ExportRequest> = {
    short: { scope: "client", edgeKey: "k".repeat(15) },
    long: { scope: "client", edgeKey: "k".repeat(257) },
    recipients: { scope: "client", edgeKey: EDGE_KEY, recipients: ["age1abc"] },
    plaintext: { scope: "client", edgeKey: EDGE_KEY, plaintext: true },
    "edge-no-key": { scope: "client", format: "edge" },
    "package-with-key": { scope: "client", format: "package", edgeKey: EDGE_KEY },
    "tenant-no-id": { scope: "tenant", edgeKey: EDGE_KEY },
    "client-with-tenant": { scope: "client", tenantId: "geral", plaintext: true },
    "bad-scope": { scope: "everything" as never, plaintext: true },
    "bad-format": { scope: "client", format: "zip" as never, plaintext: true },
  };
  for (const [name, request] of Object.entries(cases)) {
    it(`${name}: 400 invalid_request and nothing is sent`, () =>
      withExportFake(async (fake) => {
        await assert.rejects(apiFor(fake).createExport(request), (error: unknown) => {
          assert.ok(error instanceof AnhurQueryError);
          assert.equal(error.statusCode, 400);
          assert.equal(error.kind, "invalid_request");
          assert.equal(error.retryable, false);
          if (request.edgeKey) assert.ok(!allText(error).includes(request.edgeKey));
          return true;
        });
        assert.equal(fake.requests.length, 0);
      }));
  }

  it("edge key length boundaries 16 and 256 are accepted", () =>
    withExportFake(async (fake) => {
      for (const length of [16, 256]) await apiFor(fake).createExport({ scope: "client", edgeKey: "k".repeat(length) });
      assert.equal(fake.requests.length, 2);
    }));
});

describe("createExport error mapping", () => {
  const cases: Array<[string, number, string, string | undefined, string, string, number | undefined]> = [
    ["active job", 409, '{"error":"export_in_progress","detail":"x"}', undefined, "export_in_progress", "conflict", undefined],
    ["expired", 410, '{"error":"export_expired"}', undefined, "export_expired", "invalid_request", undefined],
    ["busy", 503, '{"error":"export_busy","detail":"max 2"}', "60", "export_busy", "unavailable", 60],
    ["disk", 507, '{"error":"insufficient_storage"}', undefined, "insufficient_storage", "server", undefined],
    ["scope", 403, '{"error":"admin_scope_required"}', undefined, "admin_scope_required", "auth", undefined],
    ["tenant", 404, '{"error":"tenant_not_found"}', undefined, "tenant_not_found", "not_found", undefined],
    ["bad key", 400, '{"error":"invalid_edge_key"}', undefined, "invalid_edge_key", "invalid_request", undefined],
    ["junk retry-after", 503, '{"error":"export_busy"}', "Fri, 01 Jan 2027 00:00:00 GMT", "export_busy", "unavailable", undefined],
  ];
  for (const [name, status, body, retryAfter, code, kind, expectedRetryAfter] of cases) {
    it(name, () =>
      withExportFake(async (fake) => {
        fake.createAnswer = { status, body, headers: retryAfter ? { "Retry-After": retryAfter } : undefined };
        await assert.rejects(apiFor(fake).createExport({ scope: "client", plaintext: true }), (error: unknown) => {
          assert.ok(error instanceof AnhurClientAPIError);
          assert.equal(error.statusCode, status);
          assert.equal(error.code, code);
          assert.equal(error.kind, kind);
          assert.equal(error.retryAfterSeconds, expectedRetryAfter);
          assert.equal(error.retryable, kind === "unavailable" || kind === "server");
          return true;
        });
      }));
  }
});

describe("edge key hygiene", () => {
  it("is in no error text even when the server echoes it, and not in console/JSON of newExportRequest", () =>
    withExportFake(async (fake) => {
      const request = newExportRequest({ scope: "client", edgeKey: EDGE_KEY });
      for (const answer of [
        { status: 400, body: JSON.stringify({ error: "invalid_edge_key", detail: `bad ${EDGE_KEY}` }) },
        { status: 500, body: `oops ${EDGE_KEY}` },
      ]) {
        fake.createAnswer = answer;
        await assert.rejects(apiFor(fake).createExport(request), (error: unknown) => {
          assert.ok(error instanceof AnhurClientAPIError);
          assert.ok(!allText(error).includes(EDGE_KEY), "error text leaks the edge key");
          return true;
        });
      }
      assert.ok(!inspect(request).includes(EDGE_KEY));
      assert.ok(!JSON.stringify(request).includes(EDGE_KEY));
      // The hidden field is still READ: the wire carries it.
      fake.createAnswer = undefined;
      await apiFor(fake).createExport(request);
      assert.equal(fake.requests.at(-1)?.body.edge_key, EDGE_KEY);
    }));
});

describe("exportStatus and waitForExport", () => {
  it("decodes every field", () =>
    withExportFake(async (fake) => {
      fake.statusSequence = [succeededStatus(1234)];
      const status = await apiFor(fake).exportStatus("job-1");
      assert.equal(fake.requests[0].path, "/api/v1/client/export/job-1");
      assert.deepEqual(
        { ...status, expires_at: status.expires_at?.toISOString(), created_at: status.created_at?.toISOString() },
        { job_id: "job-1", status: "succeeded", scope: "client", format: "package", plaintext: false,
          created_at: "2026-11-29T10:00:00.000Z", size_bytes: 1234, manifest_sha256: "ab12",
          expires_at: "2026-12-02T10:00:00.000Z", download_url: "/api/v1/client/export/job-1/download", error: "" },
      );
    }));

  it("failed carries the error; malformed answers and empty ids are refused", () =>
    withExportFake(async (fake) => {
      const api = apiFor(fake);
      fake.statusSequence = [{ job_id: "job-1", status: "failed", error: "disk full" }];
      const status = await api.exportStatus("job-1");
      assert.equal(status.error, "disk full");
      assert.equal(status.expires_at, null);
      for (const bad of [{ job_id: "job-1" }, { job_id: "job-1", status: "running", expires_at: "yesterday" }]) {
        fake.statusSequence = [bad];
        await assert.rejects(api.exportStatus("job-1"), (error: unknown) => {
          assert.ok(error instanceof AnhurClientAPIResponseError);
          assert.equal(error.code, "unexpected_response");
          return true;
        });
      }
      await assert.rejects(api.exportStatus(" "), AnhurQueryError);
    }));

  it("wait polls until terminal", () =>
    withExportFake(async (fake) => {
      fake.statusSequence = [{ job_id: "job-1", status: "queued" }, { job_id: "job-1", status: "running" }, succeededStatus(10)];
      const status = await apiFor(fake).waitForExport("job-1", { intervalMs: 1, timeoutMs: 5000 });
      assert.equal(status.status, "succeeded");
      assert.equal(fake.requests.length, 3);
    }));

  it("wait returns failed and times out quickly", () =>
    withExportFake(async (fake) => {
      const api = apiFor(fake);
      fake.statusSequence = [{ job_id: "job-1", status: "failed", error: "boom" }];
      const failed = await api.waitForExport("job-1", { intervalMs: 1 });
      assert.deepEqual([failed.status, failed.error], ["failed", "boom"]);
      fake.statusSequence = [{ job_id: "job-1", status: "running" }];
      const started = Date.now();
      await assert.rejects(api.waitForExport("job-1", { intervalMs: 3_600_000, timeoutMs: 50 }), AnhurExportWaitTimeout);
      assert.ok(Date.now() - started < 5000, "the sleep must be clamped to the deadline");
    }));
});
