/**
 * Shapes and local rules of the client export surface (`/api/v1/client/export*`).
 *
 * One domain: `ExportRequest` (what to export), `ExportJobStatus` (job answer),
 * `ExportDownload` (finished file) and the validation applied before a request
 * leaves the process. Responses keep the server's snake_case names; request
 * options are camelCase. Field names come from AnhurDB
 * `docs/API_CLIENT_EXPORT.md` and `server/handler/client_export*.go`. Parity:
 * Go `client/client_key_export_types.go`, Python
 * `anhurdb/client/client_key_export_types.py`.
 */

import { invalidParam, requireTenantId } from "./clientKeyErrors.js";
import type { JsonObject } from "./clientKeyTransport.js";

export type ExportScope = "client" | "tenant";
export type ExportFormat = "package" | "edge";

/** Edge key length bounds, in UTF-8 bytes (server rule: 16..256). */
export const EDGE_KEY_MIN_BYTES = 16;
export const EDGE_KEY_MAX_BYTES = 256;

/** Export job statuses (docs/API_CLIENT_EXPORT.md section 2.2). */
export const EXPORT_STATUS_QUEUED = "queued";
export const EXPORT_STATUS_RUNNING = "running";
export const EXPORT_STATUS_SUCCEEDED = "succeeded";
export const EXPORT_STATUS_FAILED = "failed";
export const EXPORT_STATUS_EXPIRED = "expired";
const TERMINAL_STATUSES: ReadonlySet<string> = new Set([
  EXPORT_STATUS_SUCCEEDED,
  EXPORT_STATUS_FAILED,
  EXPORT_STATUS_EXPIRED,
]);

/**
 * The body of `createExport`.
 *
 * Package format: set `recipients` (1..10 age public recipients) or
 * `plaintext: true`, never both. Edge format: set `edgeKey` (`format` may stay
 * unset) and neither recipients nor plaintext.
 */
export interface ExportRequest {
  scope: ExportScope;
  /** Required with scope "tenant", forbidden with "client". */
  tenantId?: string;
  recipients?: string[];
  plaintext?: boolean;
  /** Unset = package, or edge when `edgeKey` is set. */
  format?: ExportFormat;
  /** A SECRET: never in an error text; build the request with `newExportRequest`
   * to also keep it out of `console.log` / `JSON.stringify`. */
  edgeKey?: string;
}

/**
 * Build an `ExportRequest` whose `edgeKey` is NOT enumerable.
 *
 * Junior Tip [why a factory for a plain object]: an interface cannot hide a
 * field, and `console.log(request)` / `JSON.stringify(request)` print every
 * ENUMERABLE property. Defining `edgeKey` as non-enumerable keeps it readable
 * by `createExport` but invisible to those, which is how a key usually leaks
 * into a log file.
 */
export function newExportRequest(init: ExportRequest): ExportRequest {
  const { edgeKey, ...visible } = init;
  const request: ExportRequest = { ...visible };
  if (edgeKey !== undefined) Object.defineProperty(request, "edgeKey", { value: edgeKey, enumerable: false });
  return request;
}

/** The format the request means: an `edgeKey` implies edge. */
function resolvedFormat(request: ExportRequest): string {
  if (!request.format) return request.edgeKey ? "edge" : "package";
  return request.format;
}

/**
 * Apply the rules the server also enforces (it stays authoritative).
 *
 * Junior Tip [no value in a message]: a validation message may state a LENGTH
 * but never the edge key or a prefix of it — error text travels into logs,
 * traces and bug reports.
 */
export function validateExportRequest(request: ExportRequest): void {
  if (request.scope !== "client" && request.scope !== "tenant") {
    throw invalidParam('export scope must be "client" or "tenant"');
  }
  const tenantId = request.tenantId ?? "";
  if (request.scope === "tenant") requireTenantId(tenantId);
  else if (tenantId) throw invalidParam('tenant_id is not allowed with export scope "client"');
  const edgeKey = request.edgeKey ?? "";
  const format = resolvedFormat(request);
  if (format === "package") {
    if (edgeKey) throw invalidParam('edge_key requires format "edge"');
  } else if (format === "edge") {
    if ((request.recipients?.length ?? 0) > 0 || request.plaintext) {
      throw invalidParam("edge_key_exclusive: the edge format excludes recipients and plaintext");
    }
    const length = new TextEncoder().encode(edgeKey).length;
    if (length < EDGE_KEY_MIN_BYTES || length > EDGE_KEY_MAX_BYTES) {
      throw invalidParam(
        `invalid_edge_key: edge_key must be ${EDGE_KEY_MIN_BYTES} to ${EDGE_KEY_MAX_BYTES} bytes (got ${length})`,
      );
    }
  } else {
    throw invalidParam('export format must be "package" or "edge"');
  }
}

/** The JSON object sent to the server. The package format omits `format`
 * (what servers did before the edge format existed). */
export function exportWireBody(request: ExportRequest): JsonObject {
  const body: JsonObject = { scope: request.scope };
  if (request.tenantId) body.tenant_id = request.tenantId;
  if (resolvedFormat(request) === "edge") {
    body.format = "edge";
    body.edge_key = request.edgeKey;
    return body;
  }
  if (request.recipients && request.recipients.length > 0) body.recipients = [...request.recipients];
  if (request.plaintext) body.plaintext = true;
  return body;
}

/** Answer of `exportStatus` (`GET /api/v1/client/export/{job_id}`). */
export interface ExportJobStatus {
  job_id: string;
  /** One of the `EXPORT_STATUS_*` constants. */
  status: string;
  scope: string;
  /** "package" or "edge"; "" from a server that predates the field. */
  format: string;
  plaintext: boolean;
  created_at: Date | null;
  size_bytes: number;
  manifest_sha256: string;
  /** null until the package exists. */
  expires_at: Date | null;
  download_url: string;
  /** Failure text of a "failed" job. */
  error: string;
}

/** True when the job will not change again. */
export function isExportTerminal(status: Pick<ExportJobStatus, "status">): boolean {
  return TERMINAL_STATUSES.has(status.status);
}

/** A finished download: `path` is the final file (the `.partial` file was
 * renamed to it), `bytes` its size, `resumedFrom` the offset the transfer
 * continued from (0 = fresh start). */
export interface ExportDownload {
  path: string;
  bytes: number;
  resumedFrom: number;
}

/** Options of `waitForExport`. */
export interface WaitExportOptions {
  /** Pause between polls (default 5 000 ms). */
  intervalMs?: number;
  /** Total wait budget (default 30 min). */
  timeoutMs?: number;
}
