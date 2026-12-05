/**
 * The ADR-0048 L4 acervo contract through the real transport — a genuine `Memory` against a
 * stubbed `globalThis.fetch`: scopes, `specializations`, the new response blocks, the
 * subscription read, batch-content with `public_library`, and the `acervo_read_only` refusal.
 * Parity: Go `client/acervo_test.go`, Python `tests/test_acervo.py`.
 *
 * Wire shapes copied from AnhurDB feat(acervo) fee3fa9c: server/model/acervo_search.go,
 * server/model/record.go (SearchRequest.Specializations, RetrievalMeta.RefusedSpecializations /
 * Acervo, SearchResult.ProvenanceDetail), handler/acervo_subscription.go (viewOf) and
 * handler/search_scope_request.go (writeScopeLegError adds code acervo_read_only, HTTP 400).
 */

import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import {
  AnhurAcervoReadOnlyError,
  AnhurError,
  AnhurQueryError,
  SEARCH_SCOPE_LIBRARY_ALL,
  SEARCH_SCOPE_PUBLIC_LIBRARY,
  sessionsAll,
} from "../index.js";

const ACERVO_RESPONSE = {
  results: [{
    record: { id: 7, uuid: "acervo-op1-trabalhista", summary: "Art. 1" },
    similarity: 0.5,
    provenance: "public_library",
    scope: "public_library",
    provenance_detail: {
      integrator: "op1", especializacao: "trabalhista", acervo_version: "v000042",
      doc_key: "lei-1", tipo: "lei",
    },
  }],
  retrieval: {
    degraded: false,
    refused_specializations: ["tributario"],
    acervo: { ran: true, degraded: false, integrator: "op1", version: "v000042" },
  },
};
const READ_ONLY_400 = JSON.stringify({
  error: 'scope "public_library": the public library (L4 acervo) is read-only',
  code: "acervo_read_only",
});

interface Seen { method: string; path: string; query: string; body: Record<string, unknown> | undefined }

/** Stub fetch with (status, body), recording every request. */
async function withStub<T>(
  status: number,
  responseBody: unknown,
  exercise: (memory: Memory, seen: Seen[]) => Promise<T>,
): Promise<T> {
  const originalFetch = globalThis.fetch;
  const seen: Seen[] = [];
  const text = typeof responseBody === "string" ? responseBody : JSON.stringify(responseBody);
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input));
    const rawBody = typeof init?.body === "string" ? init.body : undefined;
    seen.push({
      method: init?.method ?? "GET",
      path: url.pathname,
      query: url.search,
      body: rawBody ? (JSON.parse(rawBody) as Record<string, unknown>) : undefined,
    });
    return new Response(text, { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  try {
    return await exercise(new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" }), seen);
  } finally {
    globalThis.fetch = originalFetch;
  }
}

async function caught(promise: Promise<unknown>): Promise<unknown> {
  try {
    await promise;
  } catch (thrown) {
    return thrown;
  }
  assert.fail("expected a throw");
}

describe("ADR-0048 acervo", () => {
  it("sends specializations only when set, with the pinned scope", async () => {
    await withStub(200, { results: [] }, async (memory, seen) => {
      await memory.searchPublicLibrary("q", sessionsAll(), { specializations: ["trabalhista", "civil"] });
      await memory.searchLibraryAll("q", sessionsAll());
      assert.equal(seen[0]?.body?.scope, SEARCH_SCOPE_PUBLIC_LIBRARY);
      assert.deepEqual(seen[0]?.body?.specializations, ["trabalhista", "civil"]);
      assert.equal(seen[1]?.body?.scope, SEARCH_SCOPE_LIBRARY_ALL);
      assert.equal("specializations" in (seen[1]?.body ?? {}), false);
    });
  });

  it("refuses specializations outside the acervo scopes, locally", async () => {
    await withStub(200, { results: [] }, async (memory, seen) => {
      for (const scope of ["sessions", "shared_all", "tenant_shared"] as const) {
        const refused = await caught(memory.search("q", sessionsAll(), { scope, specializations: ["trabalhista"] }));
        assert.ok(refused instanceof AnhurError);
        assert.equal((refused as AnhurError).kind, "invalid_request");
      }
      await caught(memory.searchPublicLibrary("q", sessionsAll(), { specializations: ["  "] }));
      assert.equal(seen.length, 0, "a refused call must not reach the server");
    });
  });

  it("decodes provenance_detail, refused_specializations and the acervo block", async () => {
    await withStub(200, ACERVO_RESPONSE, async (memory) => {
      const envelope = await memory.searchWithRetrieval("q", sessionsAll(), { scope: "public_library" });
      assert.deepEqual(envelope.results[0]?.provenance_detail, {
        integrator: "op1", especializacao: "trabalhista", acervo_version: "v000042",
        doc_key: "lei-1", tipo: "lei",
      });
      assert.deepEqual(envelope.retrieval?.refused_specializations, ["tributario"]);
      assert.deepEqual(envelope.retrieval?.acervo, {
        ran: true, degraded: false, integrator: "op1", version: "v000042",
      });
    });
  });

  it("exempts both library scopes from the empty-mode failure, not a single store", async () => {
    await withStub(200, { results: [], retrieval: { degraded: false } }, async (memory) => {
      for (const scope of ["public_library", "library_all"] as const) {
        await memory.search("q", sessionsAll(), { scope, mode: "semantic" });
      }
      const refused = await caught(memory.search("q", sessionsAll(), { scope: "tenant_shared", mode: "semantic" }));
      assert.ok(refused instanceof AnhurError, "a single-store scope must still fail loud");
    });
  });

  it("reads the subscription and never returns null lists", async () => {
    await withStub(200, { integrator: "op1", home: ["civil"], consultable: null }, async (memory, seen) => {
      const subscription = await memory.getAcervoSubscription();
      assert.equal(seen[0]?.method, "GET");
      assert.equal(seen[0]?.path, "/api/v1/acervo/subscription");
      assert.deepEqual(subscription, { integrator: "op1", home: ["civil"], consultable: [] });
    });
  });

  it("accepts public_library on batchReadContent only", async () => {
    await withStub(200, { "7": "Art. 1 text", "9": { chapter_title: "C", text: "t" } }, async (memory, seen) => {
      const contents = await memory.batchReadContent([7, 9, 11], { scope: "public_library" });
      assert.equal(seen[0]?.path, "/api/v1/records/batch-content");
      assert.equal(seen[0]?.query, "?scope=public_library");
      assert.deepEqual(Object.keys(contents).sort(), ["7", "9"]);
      // Runtime guard for untyped callers: every other by-id call refuses it locally.
      const refusedGet = await caught(memory.get(7, { scope: "public_library" as never }));
      assert.ok(refusedGet instanceof AnhurQueryError);
      const refusedDelete = await caught(memory.delete(7, { scope: "public_library" as never }));
      assert.ok(refusedDelete instanceof AnhurQueryError);
      assert.equal(seen.length, 1);
    });
  });

  it("types acervo_read_only and leaves a plain 400 generic", async () => {
    await withStub(400, READ_ONLY_400, async (memory) => {
      const typed = await caught(memory.search("q", sessionsAll(), { scope: "public_library" }));
      assert.ok(typed instanceof AnhurAcervoReadOnlyError);
      assert.ok(typed instanceof AnhurQueryError);
      assert.equal(typed.kind, "invalid_request");
      assert.equal(typed.statusCode, 400);
      assert.equal(typed.retryable, false);
    });
    await withStub(400, JSON.stringify({ error: "invalid scope" }), async (memory) => {
      const generic = await caught(memory.search("q", sessionsAll()));
      assert.ok(generic instanceof AnhurQueryError);
      assert.equal(generic instanceof AnhurAcervoReadOnlyError, false);
    });
  });
});
