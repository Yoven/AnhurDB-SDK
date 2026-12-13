/**
 * A body that breaks AFTER the headers arrived is a typed error (S7 F09,
 * 2026-12-13).
 *
 * `fetch()` resolves on the headers; the body is read later, outside the `try`
 * that maps `fetch()` failures. A reset or a deadline mid-body used to escape as
 * a raw `TypeError: terminated` / `DOMException` — no `kind`, no `retryable`,
 * invisible to `instanceof AnhurError`. Every read path is driven here through
 * a real SDK method with a stubbed `fetch` whose body stream fails.
 */
import { describe, it } from "node:test";
import * as assert from "node:assert/strict";
import { mkdtemp } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Memory } from "../memory.js";
import { ClientAPI } from "../clientKeyApi.js";
import { AnhurClientAPIError } from "../clientKeyErrors.js";
import { AnhurConnectionError, AnhurError } from "../errors.js";
import { bodyThatBreaks, connectionReset, deadlineMidBody, withFetchResponder } from "./fetchResponder.js";

const BASE_URL = "http://localhost:8000";

function memory(): Memory {
  return new Memory({ apiKey: "test-key-000", userId: "u", url: BASE_URL });
}

function clientApi(): ClientAPI {
  return new ClientAPI({ clientKey: "client_key_secret", url: BASE_URL });
}

/** Assert `thrown` is the contract's connection error with `kind`. */
function assertConnectionError(thrown: unknown, kind: "timeout" | "transport"): void {
  assert.ok(thrown instanceof AnhurConnectionError, `expected AnhurConnectionError, got ${String(thrown)}`);
  assert.equal(thrown.kind, kind);
  assert.equal(thrown.retryable, true);
  assert.equal(thrown.statusCode, undefined);
  assert.ok(!thrown.message.includes(BASE_URL), "the URL must never reach the message");
}

describe("body read failure after 2xx headers (data plane)", () => {
  it("a reset mid-body on a JSON verb is kind transport", async () => {
    const { thrown } = await withFetchResponder(
      () => new Response(bodyThatBreaks(connectionReset()), { status: 200 }),
      () => memory().get(1),
    );
    assertConnectionError(thrown, "transport");
  });

  it("the deadline firing mid-body on a text read is kind timeout", async () => {
    const { thrown } = await withFetchResponder(
      () => new Response(bodyThatBreaks(deadlineMidBody()), { status: 200 }),
      () => memory().readContent(1),
    );
    assertConnectionError(thrown, "timeout");
  });

  it("a reset mid-body on a byte read (getBytes) is kind transport", async () => {
    const { thrown } = await withFetchResponder(
      () => new Response(bodyThatBreaks(connectionReset()), { status: 200 }),
      () => memory().getAcervoPage("sha256:abc", 1),
    );
    assertConnectionError(thrown, "transport");
  });

  it("a body over the 100 MB cap is kind server and stops being read", async () => {
    const megabyte = new Uint8Array(1024 * 1024).fill(0x20);
    let chunksServed = 0;
    const { thrown } = await withFetchResponder(
      () => new Response(new ReadableStream<Uint8Array>({
        pull(controller) {
          chunksServed += 1;
          if (chunksServed > 200) controller.close();
          else controller.enqueue(megabyte);
        },
      }), { status: 200 }),
      () => memory().readContent(1),
    );
    assert.ok(thrown instanceof AnhurError, String(thrown));
    assert.match(thrown.message, /exceeds maximum size \(100 MB\)/);
    // It used to have no status and no kind, so it classified as "transport".
    assert.equal(thrown.kind, "server");
    assert.ok(chunksServed <= 102, `the stream was read past the cap (${chunksServed} chunks)`);
  });
});

describe("body read failure on the client-key surface", () => {
  it("a reset mid-body on a 2xx is kind transport", async () => {
    const { thrown } = await withFetchResponder(
      () => new Response(bodyThatBreaks(connectionReset()), { status: 200 }),
      () => clientApi().listChildren(),
    );
    assertConnectionError(thrown, "transport");
  });

  it("a non-2xx whose body breaks keeps its status", async () => {
    const { thrown } = await withFetchResponder(
      () => new Response(bodyThatBreaks(connectionReset()), { status: 503 }),
      () => clientApi().listChildren(),
    );
    assert.ok(thrown instanceof AnhurClientAPIError, String(thrown));
    assert.equal(thrown.statusCode, 503);
  });

  it("downloadExport: an error answer whose body breaks keeps its status", async () => {
    const destination = join(await mkdtemp(join(tmpdir(), "anhur-s7-")), "out.anhur");
    const { thrown } = await withFetchResponder(
      () => new Response(bodyThatBreaks(connectionReset()), { status: 500 }),
      () => clientApi().downloadExport("job-1", destination),
    );
    assert.ok(thrown instanceof AnhurClientAPIError, String(thrown));
    assert.equal(thrown.statusCode, 500);
  });
});
