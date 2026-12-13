/**
 * `asOf` / `since` / `until` reach `POST /api/v1/search` as `as_of` / `since`
 * / `until`, and `asOf` with a window is refused locally (S7 F05, 2026-12-13).
 *
 * The server reads all three from the search body (`model.SearchRequest`,
 * `handler/record_search.go`), but no SDK sent them: Go accepted the options
 * and dropped them, Python and TS had no way to ask. A temporal filter that
 * never leaves the process returns CURRENT data under a historical question.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import { AnhurQueryError } from "../errors.js";
import { sessionsAll } from "../sessionFilter.js";
import type { SearchOptions } from "../searchTypes.js";
import { expectNoRequest, recordWire } from "./wireRecorder.js";

function memory(): Memory {
  return new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" });
}

const EMPTY_SEARCH = { results: [] };

/** The JSON body of the single request `call` made. */
async function sentBody(call: (target: Memory) => Promise<unknown>): Promise<Record<string, unknown>> {
  const target = memory();
  const { requests } = await recordWire(EMPTY_SEARCH, () => call(target));
  assert.equal(requests.length, 1);
  assert.equal(requests[0].url.pathname, "/api/v1/search");
  return requests[0].body as Record<string, unknown>;
}

describe("search temporal filters on the wire", () => {
  it("search sends as_of", async () => {
    const body = await sentBody((target) =>
      target.search("q", sessionsAll(), { asOf: "2026-06-01T00:00:00Z" }));
    assert.equal(body.as_of, "2026-06-01T00:00:00Z");
    assert.equal("since" in body, false);
    assert.equal("until" in body, false);
  });

  it("searchSession sends since and until", async () => {
    const body = await sentBody((target) =>
      target.searchSession("q", "s1", { since: "2026-01-01T00:00:00Z", until: "2026-02-01T00:00:00Z" }));
    assert.equal(body.since, "2026-01-01T00:00:00Z");
    assert.equal(body.until, "2026-02-01T00:00:00Z");
    assert.equal("as_of" in body, false);
  });

  it("unset or empty sends none of the keys (body unchanged for old callers)", async () => {
    const body = await sentBody((target) =>
      target.search("q", sessionsAll(), { asOf: "", since: undefined }));
    assert.deepEqual(Object.keys(body).filter((key) => ["as_of", "since", "until"].includes(key)), []);
  });

  const COMBINATIONS: Array<[string, SearchOptions]> = [
    ["asOf + since", { asOf: "2026-06-01T00:00:00Z", since: "2026-01-01T00:00:00Z" }],
    ["asOf + until", { asOf: "2026-06-01T00:00:00Z", until: "2026-07-01T00:00:00Z" }],
    ["non-string asOf", { asOf: new Date() as unknown as string }],
  ];
  for (const [label, options] of COMBINATIONS) {
    it(`${label} is refused locally with a 400 query error`, async () => {
      const { requestCount, thrown } = await expectNoRequest(() => memory().search("q", sessionsAll(), options));
      assert.equal(requestCount, 0);
      assert.ok(thrown instanceof AnhurQueryError, String(thrown));
      assert.equal(thrown.statusCode, 400);
      assert.equal(thrown.kind, "invalid_request");
      assert.equal(thrown.retryable, false);
    });
  }
});
