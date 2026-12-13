/**
 * A session uuid placed in a URL path is ONE escaped segment (S7 F07,
 * 2026-12-13).
 *
 * `getSessionHistory` / `getSessionClusters` interpolated the caller's uuid
 * raw: a `/` moved the request to another route and a `?`/`#` cut the path.
 * The siblings `manifestSession` / `listChat` already escaped it.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import { recordWire } from "./wireRecorder.js";

const HOSTILE_UUID = "a/b?c#d e";
const ESCAPED = "a%2Fb%3Fc%23d%20e";

function memory(): Memory {
  return new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" });
}

describe("session uuid path escaping", () => {
  it("getSessionHistory escapes the uuid into one segment", async () => {
    const { requests } = await recordWire({ records: [], count: 0 }, () => memory().getSessionHistory(HOSTILE_UUID));
    assert.equal(requests[0].url.pathname, `/api/v1/sessions/${ESCAPED}/history`);
    assert.equal(requests[0].url.search, "");
  });

  it("getSessionClusters escapes the uuid into one segment", async () => {
    const { requests } = await recordWire({}, () => memory().getSessionClusters(HOSTILE_UUID));
    assert.equal(requests[0].url.pathname, `/api/v1/sessions/${ESCAPED}/clusters`);
    assert.equal(requests[0].url.search, "");
  });

  it("getSessionHistory with no limit asks for the whole session (no limit/offset sent)", async () => {
    const { requests } = await recordWire({ records: [], count: 0 }, () => memory().getSessionHistory("s1"));
    assert.equal(requests[0].url.search, "");
  });
});
