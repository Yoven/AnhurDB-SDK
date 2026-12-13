/**
 * Every argument the SDK refuses BEFORE a request is the contract's query
 * error: `AnhurQueryError`, HTTP 400, kind `invalid_request`, not retryable,
 * and zero requests sent (S7 F03, 2026-12-13).
 *
 * These sites threw a plain `Error` (no `kind`: a `catch` branching on
 * `instanceof AnhurError` let it fall through) or a bare `AnhurError` with no
 * status (`kind` set, but `statusCode` undefined, unlike Go's clientSide 400
 * and Python's `AnhurQueryError(400)`). Messages are unchanged.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";
import { ClientAPI } from "../clientKeyApi.js";
import { AnhurError, AnhurQueryError } from "../errors.js";
import { sessionsAll } from "../sessionFilter.js";
import { expectNoRequest, recordWire } from "./wireRecorder.js";

function memory(): Memory {
  return new Memory({ apiKey: "test-key-000", userId: "u", url: "http://localhost:8000" });
}

/** [label, the call that must be refused locally]. */
const REFUSALS: Array<[string, () => Promise<unknown>]> = [
  ["search: empty query", () => memory().search("", sessionsAll())],
  ["search: unknown mode", () => memory().search("q", sessionsAll(), { mode: "bogus" as never })],
  ["search: negative semanticTimeoutMs", () => memory().search("q", sessionsAll(), { semanticTimeoutMs: -1 })],
  ["search: specializations outside acervo", () => memory().search("q", sessionsAll(), { specializations: ["x"] })],
  ["search: acervoAsOf outside acervo", () => memory().search("q", sessionsAll(), { acervoAsOf: "2026-01-01" })],
  ["searchPublicLibrary: malformed acervoAsOf", () => memory().searchPublicLibrary("q", sessionsAll(), { acervoAsOf: "2026-1-1" })],
  ["add: empty text", () => memory().add("")],
  ["add: no open session", () => memory().add("hello")],
  ["create: empty sessionUuid", () => memory().create(" ", "hello")],
  ["create: empty text", () => memory().create("s1", "")],
  ["createInSession: empty sessionUuid", () => memory().createInSession("hello", "")],
  ["get: recordId 0", () => memory().get(0)],
  ["getGrounding: recordId 0", () => memory().getGrounding(0)],
  ["update: score field", () => memory().update(1, { score: 5 } as never)],
  ["setScore: recordId 0", () => memory().setScore(0, 5)],
  ["setScore: score 11", () => memory().setScore(1, 11)],
  ["appendMainIds: recordId 0", () => memory().appendMainIds(0, [1])],
  ["appendRelatedIds: recordId 0", () => memory().appendRelatedIds(0, [1])],
  ["linkConsolidated: consolidateId 0", () => memory().linkConsolidated([1], 0)],
  ["manifestSession: empty uuid", () => memory().manifestSession("")],
  ["listChat: empty uuid", () => memory().listChat("")],
  ["getSessionHistory: empty uuid", () => memory().getSessionHistory("")],
  ["getSessionClusters: empty uuid", () => memory().getSessionClusters("")],
  ["uploadFile chat: no session", () => memory().uploadFile("a.txt", "x", { mode: "chat" })],
  ["uploadFile chat: no episodic id", () => memory().uploadFile("a.txt", "x", { sessionId: "s1" })],
  ["getAcervoPage: empty docKey", () => memory().getAcervoPage("", 1)],
  ["getAcervoPage: page 0", () => memory().getAcervoPage("sha256:abc", 0)],
  ["new Memory: no apiKey", async () => new Memory({ apiKey: "" })],
  ["new Memory: CRLF in apiKey", async () => new Memory({ apiKey: "key\r\nX-Evil: 1" })],
  ["new ClientAPI: no clientKey", async () => new ClientAPI({ clientKey: "" })],
];

describe("local argument refusals are the contract's 400 query error", () => {
  for (const [label, call] of REFUSALS) {
    it(label, async () => {
      const { requestCount, thrown } = await expectNoRequest(call);
      assert.equal(requestCount, 0, `${label}: no request may leave the process`);
      assert.ok(thrown instanceof AnhurQueryError, `${label}: expected AnhurQueryError, got ${String(thrown)}`);
      assert.equal(thrown.statusCode, 400, `${label}: statusCode`);
      assert.equal(thrown.kind, "invalid_request", `${label}: kind`);
      assert.equal(thrown.retryable, false, `${label}: retryable`);
    });
  }
});

describe("a server that answers without a session id is not a caller mistake", () => {
  it("createSession: empty session_id in the answer is kind server, not 400", async () => {
    let thrown: unknown;
    try {
      await recordWire({}, () => memory().createSession());
    } catch (createError: unknown) {
      thrown = createError;
    }
    assert.ok(thrown instanceof AnhurError, `expected AnhurError, got ${String(thrown)}`);
    assert.equal(thrown.kind, "server");
    assert.equal(thrown.statusCode, undefined);
  });
});
