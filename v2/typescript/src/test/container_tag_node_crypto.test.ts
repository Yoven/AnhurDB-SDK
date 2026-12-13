/**
 * The container tag is SHA-256 via `node:crypto`, identical to Go and Python,
 * with or without the global WebCrypto (S7 F10, 2026-12-13).
 *
 * On Node 18 the global `crypto` is absent without a flag. The SDK used
 * `crypto.subtle` and silently fell back to DJB2 there, so one API key gave a
 * different tag in TS than in Go/Python and a user's memories split across two
 * containers. The expected hex below is what the Python implementation
 * computes — `hashlib.sha256(key.encode("utf-8")).hexdigest()[:12]` — which is
 * byte-for-byte Go's `hex.EncodeToString(sha256.Sum256([]byte(key)))[:12]`.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { Memory } from "../memory.js";

/** Key → tag, computed by the Python/Go formula (not by this SDK). */
const PARITY_VECTORS: Array<[string, string]> = [
  ["test-key-123", "mem-625faa3fbbc3"],
  ["same-key", "mem-b7f06468dced"],
  ["ak_live_0123456789abcdef", "mem-28d3439ced64"],
];

/**
 * Run `body` with `globalThis.crypto` removed — the Node 18 default — and put
 * the original property back afterwards, whatever happens.
 */
async function withoutGlobalWebCrypto(body: () => Promise<void>): Promise<void> {
  const original = Object.getOwnPropertyDescriptor(globalThis, "crypto");
  Object.defineProperty(globalThis, "crypto", { value: undefined, configurable: true, writable: true });
  try {
    await body();
  } finally {
    if (original) Object.defineProperty(globalThis, "crypto", original);
    else delete (globalThis as { crypto?: unknown }).crypto;
  }
}

describe("container tag parity (node:crypto)", () => {
  for (const [apiKey, expectedTag] of PARITY_VECTORS) {
    it(`${JSON.stringify(apiKey)} → ${expectedTag}`, async () => {
      const memory = new Memory({ apiKey });
      assert.equal(await memory.getContainerTag(), expectedTag);
    });
  }

  it("is the same tag when the global WebCrypto is missing (Node 18)", async () => {
    await withoutGlobalWebCrypto(async () => {
      const memory = new Memory({ apiKey: "test-key-123" });
      assert.equal(await memory.getContainerTag(), "mem-625faa3fbbc3");
      assert.match(await memory.getSessionId(), /^mem-625faa3fbbc3-\d{8}-\d{6}-[0-9a-f]{6}$/);
    });
  });

  it("mints a session with an explicit userId when the global WebCrypto is missing", async () => {
    await withoutGlobalWebCrypto(async () => {
      const memory = new Memory({ apiKey: "k", userId: "user-42" });
      assert.match(memory.sessionId, /^user-42-\d{8}-\d{6}-[0-9a-f]{6}$/);
    });
  });

  it("is known synchronously at construction (no mem-init placeholder)", () => {
    const memory = new Memory({ apiKey: "test-key-123" });
    assert.equal(memory.containerTag, "mem-625faa3fbbc3");
  });
});
