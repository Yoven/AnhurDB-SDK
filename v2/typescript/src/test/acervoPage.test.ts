/**
 * ADR-0049 page fields of `AcervoProvenance` and `getAcervoPage`, through the real transport —
 * a genuine `Memory` against a stubbed `globalThis.fetch`.
 * Parity: Go `client/acervo_page_test.go`, Python `tests/test_acervo_page.py`.
 */

import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import { AnhurError, SEARCH_SCOPE_PUBLIC_LIBRARY, sessionsAll } from "../index.js";

const BASE_DETAIL = {
  integrator: "op1", especializacao: "trabalhista", acervo_version: "v000042",
  doc_key: "sha256:abc123", tipo: "lei",
};
const PAGE_FIELDS = {
  page_start: 3, page_end: 4, has_page_image: true, page_prev: 2, page_next: 5,
  document_title: "CLT", document_filename: "clt.pdf",
};

function hit(detail: Record<string, unknown>): unknown {
  return {
    results: [{
      record: { id: 7, uuid: "u", summary: "Art. 1" }, similarity: 0.5,
      provenance: "public_library", provenance_detail: detail,
    }],
  };
}

interface Seen { method: string; url: string; apiKey: string | null }

async function withFetch<T>(
  respond: (url: URL) => Response,
  exercise: (memory: Memory, seen: Seen[]) => Promise<T>,
): Promise<T> {
  const originalFetch = globalThis.fetch;
  const seen: Seen[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input));
    seen.push({
      method: init?.method ?? "GET",
      url: url.pathname + url.search,
      apiKey: new Headers(init?.headers).get("X-API-Key"),
    });
    return respond(url);
  }) as typeof fetch;
  try {
    return await exercise(new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" }), seen);
  } finally {
    globalThis.fetch = originalFetch;
  }
}

const jsonReply = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

async function caught(promise: Promise<unknown>): Promise<unknown> {
  try {
    await promise;
  } catch (thrown) {
    return thrown;
  }
  assert.fail("expected a throw");
}

describe("ADR-0049 acervo pages", () => {
  it("decodes every page field", async () => {
    await withFetch(() => jsonReply(hit({ ...BASE_DETAIL, ...PAGE_FIELDS })), async (memory) => {
      const results = await memory.search("q", sessionsAll(), { scope: SEARCH_SCOPE_PUBLIC_LIBRARY });
      assert.deepEqual(results[0]?.provenance_detail, { ...BASE_DETAIL, ...PAGE_FIELDS });
      assert.equal(results[0]?.provenance_detail?.page_start, 3);
      assert.equal(results[0]?.provenance_detail?.has_page_image, true);
    });
  });

  it("a hit without page fields is the no-page state", async () => {
    await withFetch(() => jsonReply(hit({ ...BASE_DETAIL })), async (memory) => {
      const results = await memory.search("q", sessionsAll(), { scope: SEARCH_SCOPE_PUBLIC_LIBRARY });
      const detail = results[0]?.provenance_detail;
      assert.equal(detail?.page_start, undefined);
      assert.equal(detail?.has_page_image, undefined);
      assert.equal(detail?.document_title, undefined);
    });
  });

  it("builds the URL (escaped doc_key, variant), returns bytes and content type", async () => {
    const imageBytes = new Uint8Array([0, 82, 73, 70, 70, 255]);
    await withFetch((url) => url.search.includes("text")
      ? new Response("Art. 1", { status: 200, headers: { "Content-Type": "text/plain; charset=utf-8" } })
      : new Response(imageBytes, { status: 200, headers: { "Content-Type": "image/webp" } }),
    async (memory, seen) => {
      const thumb = await memory.getAcervoPage("sha256:abc/def", 3, "thumb");
      assert.equal(seen[0]?.url, "/api/v1/acervo/pages/sha256%3Aabc%2Fdef/3?variant=thumb");
      assert.equal(seen[0]?.method, "GET");
      assert.equal(seen[0]?.apiKey, "test-key-000");
      assert.deepEqual([...thumb.content], [...imageBytes]);
      assert.equal(thumb.contentType, "image/webp");
      const text = await memory.getAcervoPage("sha256:abc", 1, "text");
      assert.equal(new TextDecoder().decode(text.content), "Art. 1");
      assert.match(text.contentType, /^text\/plain/);
      await memory.getAcervoPage("sha256:abc", 2);
      assert.equal(seen[2]?.url, "/api/v1/acervo/pages/sha256%3Aabc/2?variant=webp");
    });
  });

  it("maps 404 and 403 per the error contract", async () => {
    await withFetch(() => jsonReply({ error: "no such page", code: "page_not_found" }, 404), async (memory) => {
      const missing = await caught(memory.getAcervoPage("sha256:abc", 1));
      assert.ok(missing instanceof AnhurError);
      assert.equal((missing as AnhurError).statusCode, 404);
      assert.equal((missing as AnhurError).kind, "not_found");
      assert.equal((missing as AnhurError).retryable, false);
    });
    await withFetch(() => jsonReply({ error: "forbidden", code: "insufficient_scope" }, 403), async (memory) => {
      const refused = await caught(memory.getAcervoPage("sha256:abc", 1));
      assert.ok(refused instanceof AnhurError);
      assert.equal((refused as AnhurError).statusCode, 403);
      assert.equal((refused as AnhurError).kind, "auth");
      assert.equal((refused as AnhurError).retryable, false);
    });
  });

  it("validates locally, without a request", async () => {
    await withFetch(() => jsonReply({}), async (memory, seen) => {
      const badCalls: Array<[string, number, string]> = [
        ["", 1, "webp"], ["sha256:a", 0, "webp"], ["sha256:a", -1, "webp"],
        ["sha256:a", 1.5, "webp"], ["sha256:a", 1, "png"],
      ];
      for (const [docKey, pageNumber, variant] of badCalls) {
        const refused = await caught(
          memory.getAcervoPage(docKey, pageNumber, variant as "webp"));
        assert.ok(refused instanceof AnhurError);
        assert.equal((refused as AnhurError).kind, "invalid_request");
      }
      assert.equal(seen.length, 0, "a refused call must not reach the server");
    });
  });
});
