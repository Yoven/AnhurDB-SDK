/**
 * Client export on `ClientAPI`: create, status, download (Range resume), wait.
 *
 * One domain: the four `/api/v1/client/export*` operations (client key, scope
 * `admin`). Streaming mechanics live in `clientKeyExportDownload.ts`, shapes in
 * `clientKeyExportTypes.ts`. Parity: Go `client_key_export.go`, Python
 * `client_key_export.py`.
 */

import { rename, rm } from "node:fs/promises";
import { AnhurExportWaitTimeout } from "./errors.js";
import {
  AnhurClientAPIError,
  invalidParam,
  missingField,
  unexpectedResponse,
} from "./clientKeyErrors.js";
import { downloadAttempt, partialFileSize } from "./clientKeyExportDownload.js";
import {
  exportWireBody,
  isExportTerminal,
  validateExportRequest,
  type ExportDownload,
  type ExportJobStatus,
  type ExportRequest,
  type WaitExportOptions,
} from "./clientKeyExportTypes.js";
import { ClientKeyTransport, type JsonObject } from "./clientKeyTransport.js";

const EXPORT_PATH = "/api/v1/client/export";
const PARTIAL_SUFFIX = ".partial";
const WAIT_DEFAULT_INTERVAL_MS = 5_000;
const WAIT_DEFAULT_TIMEOUT_MS = 30 * 60_000;

/** Refuse an empty job id and escape the rest for the URL path. */
function requireJobId(jobId: string): string {
  if (!(jobId ?? "").trim()) throw invalidParam("job_id is required");
  return encodeURIComponent(jobId);
}

/** Read an optional RFC 3339 timestamp (absent or "" is null). */
function timeField(answer: JsonObject, fieldName: string, path: string): Date | null {
  const value = answer[fieldName];
  if (value === undefined || value === null || value === "") return null;
  const parsed = typeof value === "string" ? new Date(value) : new Date(Number.NaN);
  if (Number.isNaN(parsed.getTime())) throw unexpectedResponse("GET", path, "a timestamp is not RFC 3339");
  return parsed;
}

function textField(answer: JsonObject, fieldName: string): string {
  const value = answer[fieldName];
  return typeof value === "string" ? value : "";
}

/**
 * A copy of a server refusal with `secret` removed from every text field.
 *
 * Junior Tip [defence in depth]: AnhurDB never echoes `edge_key` today. The
 * guarantee "the key is in no error text" must not depend on that staying true.
 * The message is built in the constructor, so the error is rebuilt.
 */
function redact(error: AnhurClientAPIError, secret: string): AnhurClientAPIError {
  const clean = (text: string): string => text.split(secret).join("[redacted]");
  return new AnhurClientAPIError(error.statusCode ?? 0, error.method, error.path, {
    code: clean(error.code),
    detail: clean(error.detail),
    errorType: error.errorType,
    body: clean(error.body),
    retryAfterSeconds: error.retryAfterSeconds,
  });
}

/** The export operations; `ClientAPI` extends this class. */
export class ClientKeyExport extends ClientKeyTransport {
  /**
   * Start an export job and return its job id (HTTP 202).
   *
   * Refusals are `AnhurClientAPIError` with `code`: 400 `recipient_required` /
   * `invalid_recipient` / `invalid_edge_key` / `edge_key_exclusive`, 403
   * `admin_scope_required`, 404 `tenant_not_found`, 409 `export_in_progress`,
   * 503 `export_busy` (`retryAfterSeconds` is the server's Retry-After), 507
   * `insufficient_storage`.
   *
   * Junior Tip [no retry, and why a 409 is not swallowed]: starting a job is not
   * idempotent. A 409 means this client already has an active job; retrying
   * would only be refused again, so the SDK reports it and the caller decides
   * whether to poll the active job.
   */
  async createExport(request: ExportRequest): Promise<string> {
    validateExportRequest(request);
    let answer: JsonObject;
    try {
      answer = await this.send("POST", EXPORT_PATH, exportWireBody(request));
    } catch (error: unknown) {
      if (request.edgeKey && error instanceof AnhurClientAPIError) throw redact(error, request.edgeKey);
      throw error;
    }
    const jobId = answer.job_id;
    if (typeof jobId !== "string" || jobId === "") {
      throw unexpectedResponse("POST", EXPORT_PATH, missingField("job_id"));
    }
    return jobId;
  }

  /** Read one job. 404 `job_not_found` covers an unknown id AND a job of another
   * client; 410 `export_expired` is the owner after the 72 hours. */
  async exportStatus(jobId: string): Promise<ExportJobStatus> {
    const path = `${EXPORT_PATH}/${requireJobId(jobId)}`;
    const answer = await this.send("GET", path);
    if (!textField(answer, "job_id") || !textField(answer, "status")) {
      throw unexpectedResponse("GET", path, missingField("status"));
    }
    return {
      job_id: textField(answer, "job_id"),
      status: textField(answer, "status"),
      scope: textField(answer, "scope"),
      format: textField(answer, "format"),
      plaintext: answer.plaintext === true,
      created_at: timeField(answer, "created_at", path),
      size_bytes: Number.isInteger(answer.size_bytes) ? (answer.size_bytes as number) : 0,
      manifest_sha256: textField(answer, "manifest_sha256"),
      expires_at: timeField(answer, "expires_at", path),
      download_url: textField(answer, "download_url"),
      error: textField(answer, "error"),
    };
  }

  /**
   * Poll `exportStatus` until the job is terminal and return that status.
   *
   * A `failed` or `expired` job is RETURNED, not thrown: its `error` text is data
   * the caller must read. Only a server refusal or `AnhurExportWaitTimeout` throws.
   *
   * Junior Tip [why the sleep is clamped to the time left]: sleeping a full
   * interval past the deadline would overshoot the timeout by up to one interval.
   */
  async waitForExport(jobId: string, options: WaitExportOptions = {}): Promise<ExportJobStatus> {
    const intervalMs = options.intervalMs && options.intervalMs > 0 ? options.intervalMs : WAIT_DEFAULT_INTERVAL_MS;
    const timeoutMs = options.timeoutMs && options.timeoutMs > 0 ? options.timeoutMs : WAIT_DEFAULT_TIMEOUT_MS;
    const deadline = Date.now() + timeoutMs;
    for (;;) {
      const status = await this.exportStatus(jobId);
      if (isExportTerminal(status)) return status;
      const remainingMs = deadline - Date.now();
      if (remainingMs <= 0) {
        throw new AnhurExportWaitTimeout(
          `export wait timed out: job ${jobId} still ${status.status} after ${timeoutMs / 1000}s`,
        );
      }
      await new Promise<void>((resolve) => setTimeout(resolve, Math.min(intervalMs, remainingMs)));
    }
  }

  /**
   * Stream a finished export to `destination` without loading it in memory.
   *
   * Bytes go to `destination + ".partial"` and the file is renamed only when the
   * size matches what the server announced, so a reader of `destination` never
   * sees a truncated package. If the partial file exists the request carries
   * `Range: bytes=N-` and a 206 appends; a 200 (Range ignored) rewrites it; a 416
   * promotes a complete partial file or discards a stale one and restarts once.
   * After an interrupted transfer call again with the same arguments.
   *
   * Junior Tip [the package is not verified here]: `manifest_sha256` is the hash
   * of MANIFEST.json INSIDE the package, not of the downloaded bytes. Compare it
   * after decrypting and unpacking, against `exportStatus`.
   */
  async downloadExport(jobId: string, destination: string): Promise<ExportDownload> {
    const path = `${EXPORT_PATH}/${requireJobId(jobId)}/download`;
    if (!(destination ?? "").trim()) throw invalidParam("destination path is required");
    const partialPath = destination + PARTIAL_SUFFIX;
    for (let attempt = 0; attempt < 2; attempt++) {
      const offset = await partialFileSize(partialPath);
      const outcome = await downloadAttempt({
        url: this.baseUrl + path, path, partialPath, offset, clientKey: this.clientKey, timeoutMs: this.timeoutMs,
      });
      if (outcome === "restart") {
        await rm(partialPath, { force: true });
        continue;
      }
      await rename(partialPath, destination);
      return { path: destination, bytes: outcome.finalSize, resumedFrom: outcome.resumedFrom };
    }
    throw unexpectedResponse("GET", path, "server kept answering 416 for a fresh download");
  }
}
