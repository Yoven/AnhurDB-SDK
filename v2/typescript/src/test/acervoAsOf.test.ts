/**
 * ADR-0049 §9: validity fields on the L4 hit and the `acervoAsOf` request day, through the real
 * transport (a genuine `Memory` against a stubbed `globalThis.fetch`).
 * Parity: Go `client/acervo_as_of_test.go`, Python `tests/test_acervo_as_of.py`.
 */

import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import {
  AnhurError, SEARCH_SCOPE_LIBRARY_ALL, SEARCH_SCOPE_PUBLIC_LIBRARY, sessionsAll,
} from "../index.js";

const BASE_DETAIL = {
  integrator: "op1", especializacao: "trabalhista", acervo_version: "v1", doc_key: "d", tipo: "lei",
};
const BAD_DAYS = ["2026-1-5", "2026-01-05T00:00:00Z", " 2026-01-05", "1899-12-31", "2100-01-01", "not-a-date"];

function hit(detail: Record<string, unknown>): unknown {
  return {
    results: [{
      record: { id: 7, uuid: "u", summary: "Art. 1" }, similarity: 0.5,
      provenance: "public_library", provenance_detail: detail,
    }],
  };
}

/** Runs `exercise` with a stubbed fetch that records every JSON request body. */
async function withBodies<T>(
  reply: unknown,
  exercise: (memory: Memory, bodies: Record<string, unknown>[]) => Promise<T>,
): Promise<T> {
  const originalFetch = globalThis.fetch;
  const bodies: Record<string, unknown>[] = [];
  globalThis.fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
    if (typeof init?.body === "string") {
      bodies.push(JSON.parse(init.body) as Record<string, unknown>);
    }
    return new Response(JSON.stringify(reply), { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  try {
    return await exercise(new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" }), bodies);
  } finally {
    globalThis.fetch = originalFetch;
  }
}

describe("ADR-0049 acervo validity and acervo_as_of", () => {
  it("decodes the validity fields; absent keys mean no bound", async () => {
    const detail = {
      ...BASE_DETAIL, source_url: "https://example.org/lei", valid_from: "2020-01-01", valid_to: "2024-12-31",
    };
    await withBodies(hit(detail), async (memory) => {
      const results = await memory.search("q", sessionsAll(), { scope: SEARCH_SCOPE_PUBLIC_LIBRARY });
      assert.equal(results[0]?.provenance_detail?.source_url, "https://example.org/lei");
      assert.equal(results[0]?.provenance_detail?.valid_from, "2020-01-01");
      assert.equal(results[0]?.provenance_detail?.valid_to, "2024-12-31");
    });
    await withBodies(hit({ ...BASE_DETAIL }), async (memory) => {
      const results = await memory.search("q", sessionsAll(), { scope: SEARCH_SCOPE_PUBLIC_LIBRARY });
      assert.equal(results[0]?.provenance_detail?.source_url, undefined);
      assert.equal(results[0]?.provenance_detail?.valid_from, undefined);
      assert.equal(results[0]?.provenance_detail?.valid_to, undefined);
    });
  });

  it("sends acervo_as_of with its exact key, from search and both convenience methods", async () => {
    await withBodies({ results: [] }, async (memory, bodies) => {
      await memory.search("q", sessionsAll(), { scope: SEARCH_SCOPE_PUBLIC_LIBRARY, acervoAsOf: "2023-06-30" });
      await memory.searchPublicLibrary("q", sessionsAll(), { acervoAsOf: "2023-06-30" });
      await memory.searchLibraryAll("q", sessionsAll(), { acervoAsOf: "2023-06-30" });
      await memory.searchLibraryAll("q", sessionsAll());
      assert.equal(bodies[0]?.acervo_as_of, "2023-06-30");
      assert.equal(bodies[1]?.acervo_as_of, "2023-06-30");
      assert.equal(bodies[2]?.acervo_as_of, "2023-06-30");
      assert.equal(bodies[2]?.scope, SEARCH_SCOPE_LIBRARY_ALL);
      assert.equal("acervo_as_of" in (bodies[3] ?? {}), false);
    });
  });

  it("refuses locally for other scopes and malformed days (no request sent)", async () => {
    await withBodies({ results: [] }, async (memory, bodies) => {
      for (const scope of ["sessions", "shared_all", "tenant_shared"] as const) {
        await assert.rejects(
          memory.search("q", sessionsAll(), { scope, acervoAsOf: "2023-06-30" }),
          (thrown: unknown) => thrown instanceof AnhurError,
        );
      }
      for (const badDay of BAD_DAYS) {
        await assert.rejects(
          memory.searchPublicLibrary("q", sessionsAll(), { acervoAsOf: badDay }),
          (thrown: unknown) => thrown instanceof AnhurError,
          badDay,
        );
      }
      assert.deepEqual(bodies, []);
    });
  });
});
