/**
 * `downloadExport` mechanics: stream a finished export to disk and resume a
 * partial file with HTTP Range.
 *
 * One domain: ONE `GET .../download` attempt written to `<destination>.partial`.
 * The orchestration (retry once after a 416, the final rename) lives in
 * `clientKeyExport.ts`. Parity: Go `client_key_export_download.go`, Python
 * `client_key_export_download.py`.
 *
 * Junior Tip [why not `send`]: `send` reads the whole body into memory and
 * parses JSON; a package is gigabytes of binary. This path hands each chunk to
 * the file as it arrives and awaits the write, so memory stays at one chunk and
 * a slow disk slows the network read (backpressure).
 */

import { open, stat } from "node:fs/promises";
import { AnhurConnectionError } from "./errors.js";
import { AnhurClientAPIError, parseRetryAfter, unexpectedResponse } from "./clientKeyErrors.js";
import { USER_AGENT } from "./version.js";
import { readErrorBodyExcerpt } from "./clientResponse.js";

const ERROR_BODY_LIMIT = 64 * 1024;

/** Size of the partial file, 0 when it does not exist. */
export async function partialFileSize(partialPath: string): Promise<number> {
  try {
    const info = await stat(partialPath);
    return info.isFile() ? info.size : 0;
  } catch {
    return 0;
  }
}

/** Read the Content-Range of a 206 ("bytes START-END/TOTAL") or 416 (a star
 * instead of the span): `start` is -1 for the star form, `total` is -1 when the
 * server wrote a star. null when malformed. */
export function parseContentRange(headerValue: string | null): { start: number; total: number } | null {
  const match = /^bytes (?:(\d+)-\d+|\*)\/(\d+|\*)$/.exec((headerValue ?? "").trim());
  if (match === null) return null;
  return { start: match[1] === undefined ? -1 : Number(match[1]), total: match[2] === "*" ? -1 : Number(match[2]) };
}

/** The result of one attempt: a finished size, or "delete the partial and ask again". */
export type AttemptOutcome = { finalSize: number; resumedFrom: number } | "restart";

export interface AttemptInput {
  url: string;
  path: string;
  partialPath: string;
  offset: number;
  clientKey: string;
  timeoutMs: number;
}

/**
 * Perform ONE GET.
 *
 * Junior Tip [timeout is per read, not total]: `AbortSignal.timeout(30 s)` would
 * cut any package that takes longer than that to download. The controller below
 * is armed for the connection and re-armed on every chunk, so a stalled server
 * still fails but a long healthy transfer does not.
 */
export async function downloadAttempt(input: AttemptInput): Promise<AttemptOutcome> {
  const { url, path, partialPath, offset, clientKey, timeoutMs } = input;
  const controller = new AbortController();
  let idleTimer = setTimeout(() => controller.abort(), timeoutMs);
  const rearm = (): void => {
    clearTimeout(idleTimer);
    idleTimer = setTimeout(() => controller.abort(), timeoutMs);
  };
  const headers: Record<string, string> = {
    "X-API-Key": clientKey,
    "User-Agent": USER_AGENT,
    // identity: a decompressed body would break the byte offsets Range relies on.
    "Accept-Encoding": "identity",
  };
  if (offset > 0) headers.Range = `bytes=${offset}-`;
  try {
    let response: Response;
    try {
      response = await fetch(url, { method: "GET", headers, redirect: "error", signal: controller.signal });
    } catch (error: unknown) {
      throw transportFailure(error);
    }
    if (response.status === 200) return await writeBody(response, partialPath, 0, contentLength(response), rearm, path);
    if (response.status === 206) {
      const range = parseContentRange(response.headers.get("Content-Range"));
      if (range === null || range.start !== offset || offset === 0) {
        throw unexpectedResponse("GET", path, "206 answer does not continue the requested offset");
      }
      return await writeBody(response, partialPath, offset, range.total >= 0 ? range.total : null, rearm, path);
    }
    if (response.status === 416) {
      const range = parseContentRange(response.headers.get("Content-Range"));
      if (offset > 0 && range !== null && range.total === offset) return { finalSize: offset, resumedFrom: offset };
      if (offset > 0) return "restart";
    }
    // Never throws (S7 F09): a body that breaks mid-read must not hide the status.
    const text = (await readErrorBodyExcerpt(response)).slice(0, ERROR_BODY_LIMIT);
    throw AnhurClientAPIError.fromBody(
      response.status, "GET", path, text, parseRetryAfter(response.headers.get("Retry-After")),
    );
  } finally {
    clearTimeout(idleTimer);
  }
}

/** Content-Length of a 200 answer, null when absent. */
function contentLength(response: Response): number | null {
  const text = response.headers.get("Content-Length");
  return text !== null && /^\d+$/.test(text) ? Number(text) : null;
}

/** Map a fetch/stream failure to the SDK's connection error. SECURITY: never
 * quote the URL (server address ends up in logs). */
function transportFailure(error: unknown): AnhurConnectionError {
  if (error instanceof Error && (error.name === "AbortError" || error.name === "TimeoutError")) {
    return new AnhurConnectionError(
      "Failed to connect to AnhurDB: request timeout (the server may still have processed it)", undefined, "timeout",
    );
  }
  const cause = error instanceof Error && error.cause instanceof Error ? error.cause.message : "";
  return new AnhurConnectionError(`Failed to connect to AnhurDB: ${cause || (error instanceof Error ? error.message : "stream error")}`);
}

/** Copy the body to the partial file (appending when `offset` > 0) and check the
 * final size against `expectedTotal` (null = unknown). The partial file stays on
 * disk if the transfer breaks: it is the resume point. */
async function writeBody(
  response: Response,
  partialPath: string,
  offset: number,
  expectedTotal: number | null,
  rearm: () => void,
  path: string,
): Promise<AttemptOutcome> {
  if (response.body === null) throw unexpectedResponse("GET", path, "download answer has no body");
  const file = await open(partialPath, offset > 0 ? "a" : "w", 0o600);
  let written = 0;
  try {
    const reader = response.body.getReader();
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        rearm();
        await file.write(value);
        written += value.byteLength;
      }
    } catch (error: unknown) {
      throw transportFailure(error);
    }
    await file.sync();
  } finally {
    await file.close();
  }
  const finalSize = offset + written;
  if (expectedTotal !== null && finalSize !== expectedTotal) {
    throw unexpectedResponse(
      "GET", path, `download ended at ${finalSize} of ${expectedTotal} bytes; call downloadExport again to resume`,
    );
  }
  return { finalSize, resumedFrom: offset };
}
