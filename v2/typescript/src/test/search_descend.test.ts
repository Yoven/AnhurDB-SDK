/**
 * ADR-0041: `descend` on the TypeScript SDK. Same cases as Go
 * `client/search_descend_test.go` and Python `tests/test_search_descend.py`.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import { sessionsAll } from "../sessionFilter.js";

async function capture(
  responseBody: unknown,
  invoke: (memory: Memory) => Promise<unknown>,
): Promise<{ body: Record<string, unknown>; value: unknown }> {
  const originalFetch = globalThis.fetch;
  let body: Record<string, unknown> = {};
  globalThis.fetch = (async (_url: unknown, init: RequestInit) => {
    body = JSON.parse(String(init.body ?? "{}")) as Record<string, unknown>;
    return new Response(JSON.stringify(responseBody), { status: 200, headers: { "content-type": "application/json" } });
  }) as unknown as typeof fetch;
  try {
    const value = await invoke(new Memory({ apiKey: "key", userId: "u", url: "http://localhost:8000" }));
    return { body, value };
  } finally {
    globalThis.fetch = originalFetch;
  }
}

describe("descend (ADR-0041)", () => {
  it("is omitted unless asked", async () => {
    const flat = await capture({ results: [] }, (memory) => memory.search("q", sessionsAll()));
    assert.equal("descend" in flat.body, false);
    const explicitFalse = await capture({ results: [] }, (memory) => memory.search("q", sessionsAll(), { descend: false }));
    assert.equal("descend" in explicitFalse.body, false);
    const asked = await capture({ results: [] }, (memory) => memory.search("q", sessionsAll(), { descend: true }));
    assert.equal(asked.body.descend, true);
  });

  it("decodes path, index and descend_used; a flat hit keeps no path key", async () => {
    const reply = {
      results: [
        { record: { id: 7 }, similarity: 0.4, path: [{ id: 3, type: "hub", summary: "h" }, { id: 5, type: "document", summary: "d" }] },
        { record: { id: 8 }, similarity: 0.9 },
      ],
      index: [{ id: 3, type: "hub", summary: "h" }],
      retrieval: { mode: "balanced", descend_used: true },
    };
    const { value } = await capture(reply, (memory) => memory.searchWithRetrieval("q", sessionsAll(), { descend: true }));
    const outcome = value as { results: Array<{ path?: unknown[] }>; index?: Array<{ id: number }>; retrieval?: { descend_used?: boolean } };
    assert.equal(outcome.results[0]!.path!.length, 2);
    assert.equal("path" in outcome.results[1]!, false);
    assert.equal(outcome.index![0]!.id, 3);
    assert.equal(outcome.retrieval!.descend_used, true);
  });

  it("answers without index/path when the server sent none (no pyramid)", async () => {
    const { value } = await capture({ results: [{ record: { id: 1 }, similarity: 0.5 }], retrieval: { mode: "balanced" } },
      (memory) => memory.searchWithRetrieval("q", sessionsAll(), { descend: true }));
    const outcome = value as { index?: unknown };
    assert.equal(outcome.index, undefined);
  });
});
