/**
 * A `fetch` stub that answers with a Response the TEST builds — status,
 * headers and, above all, a body stream that can break halfway.
 *
 * WHY (2026-12-13, S7): `wireRecorder.ts` always answers a complete 200 JSON
 * body, which is enough to see what the SDK SENT. The error-contract and
 * body-read tests need the opposite: control over what the SDK RECEIVES,
 * including a stream that resets or stalls after the headers arrived. Driving
 * the real SDK method against such a Response is what makes the assertion
 * land on the production response→error path, not on a hand-built error.
 */

/** Result of one stubbed run: what the call threw (or returned) and the URLs hit. */
export interface RespondedRun {
  thrown: unknown;
  value: unknown;
  requestUrls: string[];
}

/**
 * Run `call` while every `fetch` is answered by `respond()`; the real fetch is
 * restored in `finally` so a failing assertion cannot leak the stub.
 */
export async function withFetchResponder(
  respond: () => Response,
  call: () => Promise<unknown>,
): Promise<RespondedRun> {
  const originalFetch = globalThis.fetch;
  const requestUrls: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requestUrls.push(String(input));
    return respond();
  }) as typeof fetch;
  let thrown: unknown;
  let value: unknown;
  try {
    value = await call();
  } catch (callError: unknown) {
    thrown = callError;
  } finally {
    globalThis.fetch = originalFetch;
  }
  return { thrown, value, requestUrls };
}

/**
 * A body that delivers `firstChunk`, then fails with `failure` on the next
 * read — the shape of a connection reset (`TypeError: terminated`) or of the
 * request timeout firing mid-body (`DOMException` "TimeoutError").
 */
export function bodyThatBreaks(failure: unknown, firstChunk = '{"partial":'): ReadableStream<Uint8Array> {
  let pullCount = 0;
  return new ReadableStream<Uint8Array>({
    pull(controller) {
      pullCount += 1;
      if (pullCount === 1) {
        controller.enqueue(new TextEncoder().encode(firstChunk));
        return;
      }
      controller.error(failure);
    },
  });
}

/** What undici rejects a body read with when the peer resets the socket. */
export function connectionReset(): TypeError {
  return new TypeError("terminated", { cause: new Error("other side closed") });
}

/** What undici rejects a body read with when `AbortSignal.timeout` fires mid-body. */
export function deadlineMidBody(): DOMException {
  return new DOMException("The operation was aborted due to timeout", "TimeoutError");
}
