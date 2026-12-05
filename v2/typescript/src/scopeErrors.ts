/**
 * AnhurDB TypeScript SDK — the three L2 tenant-library answers (ADR-0029) as
 * typed errors: a library store that collides with a registered tenant, an
 * upload id ambiguous across planes, and a library delete-by-file that failed
 * on one of its two stores. Parity: Go `client/scope_errors.go`, Python
 * `anhurdb/client/scope_errors.py`.
 *
 * Wire shapes (AnhurDB fix/l2-lib-scope, 4574c4d):
 *  - collision: HTTP 409 `{"error": "...tenant library store id is a registered
 *    tenant; rename one of the two tenants before using tenant_shared", "code":
 *    "tenant_library_collision"}` on EVERY door — search, by-id, delete-by-file
 *    and upload (`handler/search_scope_request.go:35-43,109-118`
 *    writeScopeLegError; upload `handler/upload.go:133-135`). An unreadable
 *    tenant registry is HTTP 503 (upload included) and stays the ordinary
 *    retryable unavailable error.
 *  - ambiguous upload status: HTTP 409 `{"error": "record N is a file upload in
 *    more than one plane; pass ?scope=..."}` (`handler/upload_status_scope.go:186-191`).
 *  - partial delete: HTTP 500 `{"error", "partial": true, "legs": [...]}`
 *    (`handler/record_delete_file_library.go:53-57`).
 *
 * Junior Tip [the code is the contract; the sentence is decoration — 4.0.0]:
 * the collision sentence names the store and the fix and may be reworded at
 * any time. Until 4.0.0 the SDK also matched it (and a 400 on upload) for
 * servers older than 4574c4d; AnhurDB is the only server and always sends the
 * code, so a 409 without it — or any 400 — is now an ordinary error. The
 * ambiguous-upload 409 below is different: the server sends NO code for it
 * (`handler/upload_status_scope.go:186-191`), so its sentence IS the current
 * contract. The session-record-limit 409 has its own code and is checked FIRST
 * in clientResponse.ts, so the two can never be confused.
 */

import { AnhurError, AnhurQueryError } from "./errors.js";
import type { DeleteFileLeg } from "./deleteFileTypes.js";

/** The machine-readable `code` of the collision refusal (server
 * `service.TenantLibraryCollisionErrorCode`). */
export const TENANT_LIBRARY_COLLISION_CODE = "tenant_library_collision";
const UPLOAD_STATUS_AMBIGUOUS_TEXT = "is a file upload in more than one plane";
const MESSAGE_EXCERPT_CHARS = 500;

/** The tenant library store `{c}_{t}_lib` is another registered tenant's
 * store; every tenant_shared call is refused. Never retryable: it heals only
 * when an operator renames one of the two tenants. `statusCode` is always 409. */
export class AnhurTenantLibraryCollisionError extends AnhurQueryError {
  readonly serverMessage: string;

  constructor(message: string, serverMessage: string) {
    super(message, 409, "conflict");
    this.name = "AnhurTenantLibraryCollisionError";
    this.serverMessage = serverMessage;
  }
}

/** The machine-readable `code` of the acervo write refusal (server
 * `service.AcervoReadOnlyErrorCode`; gRPC reason `ACERVO_READ_ONLY`). */
export const ACERVO_READ_ONLY_CODE = "acervo_read_only";

/** A write named scope `public_library` or `library_all` (ADR-0048): HTTP 400 with `code ===
 * "acervo_read_only"`. Never retryable: the acervo is published by the integrator through the
 * lake, never through a tenant API. `statusCode` is always 400, `kind` is `invalid_request`. */
export class AnhurAcervoReadOnlyError extends AnhurQueryError {
  readonly serverMessage: string;

  constructor(message: string, serverMessage: string) {
    super(message, 400, "invalid_request");
    this.name = "AnhurAcervoReadOnlyError";
    this.serverMessage = serverMessage;
  }
}

/** An unscoped `uploadStatus` matched a file row in more than one plane (HTTP
 * 409). Pass `{ scope: upload.scope }`. Not retryable. */
export class AnhurUploadStatusAmbiguousError extends AnhurQueryError {
  readonly serverMessage: string;

  constructor(message: string, serverMessage: string) {
    super(message, 409, "conflict");
    this.name = "AnhurUploadStatusAmbiguousError";
    this.serverMessage = serverMessage;
  }
}

/** A tenant-library `deleteFile` ran on its two stores (two Raft groups, no
 * cross-group transaction) and at least one failed: HTTP 500 `partial: true`.
 * `legs` holds EVERY leg's outcome, the successful ones too.
 *
 * Junior Tip [retryable on purpose]: the server's delete is keyed by
 * (session, prefix) and is idempotent, and a leg already emptied is not
 * dispatched again, so repeating the same call is the documented recovery. */
export class AnhurLibraryDeletePartialError extends AnhurError {
  readonly legs: DeleteFileLeg[];
  readonly serverMessage: string;

  constructor(message: string, legs: DeleteFileLeg[], serverMessage: string) {
    super(message, 500, "server");
    this.name = "AnhurLibraryDeletePartialError";
    this.legs = legs;
    this.serverMessage = serverMessage;
  }
}

/** The parsed error body, or the raw text as `error` when it is not JSON. */
function parseErrorBody(bodyText: string): Record<string, unknown> {
  try {
    const parsed: unknown = JSON.parse(bodyText);
    if (parsed !== null && typeof parsed === "object" && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // fall through: plain text
  }
  return { error: bodyText };
}

/**
 * Return the typed L2 error for (status, FULL body), or null. The caller passes
 * the untruncated body: partial-delete legs can exceed the message excerpt.
 */
export function scopeErrorFromResponse(statusCode: number, bodyText: string): AnhurError | null {
  if (statusCode !== 400 && statusCode !== 409 && statusCode !== 500) return null;
  const fields = parseErrorBody(bodyText);
  const serverMessage = typeof fields.error === "string" ? fields.error.trim() : "";
  const excerpt = serverMessage.slice(0, MESSAGE_EXCERPT_CHARS);
  if (statusCode === 400 && fields.code === ACERVO_READ_ONLY_CODE) {
    return new AnhurAcervoReadOnlyError(
      `AnhurDB refused the write (HTTP 400): ${excerpt} (the acervo is read-only; not retryable)`,
      serverMessage,
    );
  }
  if (statusCode === 409 && fields.code === TENANT_LIBRARY_COLLISION_CODE) {
    return new AnhurTenantLibraryCollisionError(
      `AnhurDB refused the tenant library (HTTP 409): ${excerpt} ` +
        "(not retryable: rename one of the two tenants)",
      serverMessage,
    );
  }
  if (statusCode === 409 && serverMessage.includes(UPLOAD_STATUS_AMBIGUOUS_TEXT)) {
    return new AnhurUploadStatusAmbiguousError(
      `Conflict (HTTP 409): ${excerpt} (pass { scope: upload.scope })`,
      serverMessage,
    );
  }
  if (statusCode === 500 && fields.partial === true) {
    const rawLegs = Array.isArray(fields.legs) ? fields.legs : [];
    const legs = rawLegs.filter(
      (leg): leg is DeleteFileLeg => leg !== null && typeof leg === "object",
    );
    return new AnhurLibraryDeletePartialError(
      `Server error (HTTP 500): ${excerpt} (partial tenant library delete; retry is safe)`,
      legs,
      serverMessage,
    );
  }
  return null;
}
