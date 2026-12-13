/**
 * AnhurDB TypeScript SDK — reading a response BODY after the headers arrived:
 * bounded in bytes, and every failure typed.
 *
 * One domain in one sentence: turn `response.body` into bytes (or text) without
 * ever buffering more than the cap and without ever letting a stream error
 * escape as a raw `TypeError`/`DOMException`. Every transport (`client.ts`,
 * `clientKeyTransport.ts`) reads its successful bodies through here.
 *
 * Junior Tip [why the headers arriving is not the end of the risk, 2026-12-13,
 * S7 F09]: `fetch()` resolves as soon as the status line and headers are in.
 * The body is still on the wire. If the server stalls (the request timeout
 * fires mid-body) or the connection resets, it is `response.text()` /
 * `arrayBuffer()` that rejects — OUTSIDE the `try` that maps `fetch()` errors.
 * Callers then got an untyped `TypeError: terminated` with no `kind` and no
 * `retryable`, so a `catch (e) { if (e instanceof AnhurError) ... }` block let
 * a plain network blip fall through as an unknown bug.
 */

import { AnhurConnectionError, AnhurError } from "./errors.js";

/** Maximum response body size: 100 MB (memory-exhaustion protection). */
export const MAX_RESPONSE_SIZE = 100 * 1024 * 1024;

/** What the body reader needs to know to word its errors. */
export interface BodyReadLimits {
  /** The timeout that bounds this request, quoted in a timeout message. */
  timeoutMs: number;
  /** Byte cap; defaults to {@link MAX_RESPONSE_SIZE}. Tests pass a small one. */
  maxBytes?: number;
}

/**
 * Read the whole body as bytes, refusing to hold more than the cap.
 *
 * Junior Tip [why count while streaming, not after]: the old check measured the
 * string AFTER `response.text()` had buffered all of it, and in UTF-16 code
 * units — so a 2 GB hostile answer was fully loaded before being "refused", and
 * the 100 MB figure was not even bytes. Counting each chunk as it arrives and
 * cancelling the stream at the cap is the only version that protects the heap.
 *
 * @throws {AnhurError} kind `server` when the body exceeds the cap: the size is
 *   the server's doing. It used to be built with no status and no kind, which
 *   classified it `transport` — "never reached the server" — a lie, since the
 *   server answered. `server` keeps the contract's default retryable flag.
 * @throws {AnhurConnectionError} kind `timeout` (the request deadline fired
 *   mid-body) or `transport` (reset, truncated stream).
 */
export async function readBodyBytes(response: Response, limits: BodyReadLimits): Promise<Uint8Array> {
  const maxBytes = limits.maxBytes ?? MAX_RESPONSE_SIZE;
  if (response.body === null) return new Uint8Array(0);
  const reader = response.body.getReader();
  const chunks: Uint8Array[] = [];
  let totalBytes = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      totalBytes += value.byteLength;
      if (totalBytes > maxBytes) {
        // Stop the transfer: the rest of the body must never be pulled.
        await reader.cancel().catch(() => undefined);
        throw oversizeError(maxBytes);
      }
      chunks.push(value);
    }
  } catch (readError: unknown) {
    if (readError instanceof AnhurError) throw readError;
    throw bodyReadFailure(readError, limits.timeoutMs);
  }
  return concatenateChunks(chunks, totalBytes);
}

/**
 * Read the whole body as UTF-8 text through {@link readBodyBytes} (same cap,
 * same typed errors). Invalid UTF-8 is replaced, never thrown, exactly as
 * `response.text()` does.
 */
export async function readBodyText(response: Response, limits: BodyReadLimits): Promise<string> {
  const bodyBytes = await readBodyBytes(response, limits);
  return new TextDecoder("utf-8").decode(bodyBytes);
}

/** One contiguous buffer from the received chunks. */
function concatenateChunks(chunks: Uint8Array[], totalBytes: number): Uint8Array {
  if (chunks.length === 1) return chunks[0];
  const joined = new Uint8Array(totalBytes);
  let writeOffset = 0;
  for (const chunk of chunks) {
    joined.set(chunk, writeOffset);
    writeOffset += chunk.byteLength;
  }
  return joined;
}

/** The cap refusal. Kind `server`: the size is the server's doing, not the network's. */
function oversizeError(maxBytes: number): AnhurError {
  return new AnhurError(
    `Response exceeds maximum size (${maxBytes / (1024 * 1024)} MB)`,
    undefined,
    "server",
  );
}

/**
 * Map a stream failure to the contract's connection error.
 *
 * Junior Tip [why both "TimeoutError" and "AbortError"]: the request's
 * `AbortSignal.timeout` also aborts the body; undici rejects the read with a
 * DOMException named "TimeoutError" (some runtimes say "AbortError"). Anything
 * else (a reset says `TypeError: terminated`) is `transport`. SECURITY: the
 * message quotes the error's own text, never the URL or a header.
 */
function bodyReadFailure(readError: unknown, timeoutMs: number): AnhurConnectionError {
  if (readError instanceof Error && (readError.name === "TimeoutError" || readError.name === "AbortError")) {
    return new AnhurConnectionError(
      `request timed out after ${timeoutMs / 1000}s while reading the response ` +
        "(the server may still have processed it)",
      undefined,
      "timeout",
    );
  }
  const causeText = readError instanceof Error && readError.cause instanceof Error ? readError.cause.message : "";
  const errorText = readError instanceof Error ? readError.message : String(readError);
  return new AnhurConnectionError(
    `connection lost while reading the AnhurDB response: ${causeText || errorText || "stream error"}`,
  );
}
