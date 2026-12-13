/**
 * AnhurDB TypeScript SDK — the error taxonomy every failure arrives as.
 *
 * Split out of `types.ts` (house cut, ~300 lines; `types.ts` was 808) because
 * the error contract is a domain of its own: it is the ONE thing every caller
 * writes a `catch` block against, and it changes for reasons that have nothing
 * to do with the request/response shapes that fill the rest of `types.ts`.
 * `types.ts` re-exports everything here, so no import path changed.
 *
 * Junior Tip [why the classification and not the class is the contract]: there
 * are five error classes but nine `kind`s, and callers branch on `kind` and
 * `retryable`, never on the class name or the message text. A message is
 * decoration for a human; `kind` is the machine-readable reason. Any new
 * failure the SDK can produce MUST arrive with the right `kind`, including the
 * ones the SDK raises BEFORE any HTTP happens — see `AnhurQueryError`.
 */

/** Failure classification, so callers branch on meaning instead of on strings. */
export type AnhurErrorKind =
  | "auth"
  | "invalid_request"
  | "not_found"
  | "conflict"
  | "rate_limited"
  | "unavailable"
  | "timeout"
  | "transport"
  | "server";

const RETRYABLE_KINDS: ReadonlySet<AnhurErrorKind> = new Set([
  "rate_limited",
  "unavailable",
  "timeout",
  "transport",
  "server",
]);

/** Classify an HTTP status. `undefined` means the request never reached the server. */
export function kindForStatus(statusCode?: number): AnhurErrorKind {
  if (statusCode === undefined) return "transport";
  if (statusCode === 401 || statusCode === 403) return "auth";
  if (statusCode === 404) return "not_found";
  if (statusCode === 409) return "conflict";
  if (statusCode === 429) return "rate_limited";
  if (statusCode === 503) return "unavailable";
  if (statusCode >= 400 && statusCode < 500) return "invalid_request";
  return "server";
}

/** Base error for all AnhurDB SDK errors.
 *
 * `statusCode` carries the HTTP status when the error came from an HTTP
 * response (undefined otherwise) — callers branch on the REAL status instead
 * of parsing the message (e.g. `waitForUpload` treats a transient 404 as
 * "still processing"). */
export class AnhurError extends Error {
  readonly statusCode?: number;
  readonly kind: AnhurErrorKind;
  /** Whether repeating the same call could give a different result.
   *
   * Junior Tip [not the same as "safe to retry"]: a timeout on a WRITE means
   * the server may or may not have committed it. The SDK never auto-retries
   * writes — idempotency is the caller's decision. See SDK_ERROR_CONTRACT.md. */
  readonly retryable: boolean;

  /**
   * @param retryable - Override for the kind's default. Only for a failure
   *   whose kind is retryable in general but NOT in this case (a 500
   *   `content_integrity` is `server` and permanent). Omit it everywhere else.
   */
  constructor(message: string, statusCode?: number, kind?: AnhurErrorKind, retryable?: boolean) {
    const resolvedKind = kind ?? kindForStatus(statusCode);
    // A message is never empty: an unexplained failure is unactionable.
    super(message || defaultMessageFor(resolvedKind, statusCode));
    this.name = "AnhurError";
    this.statusCode = statusCode;
    this.kind = resolvedKind;
    this.retryable = retryable ?? RETRYABLE_KINDS.has(resolvedKind);
  }
}

function defaultMessageFor(kind: AnhurErrorKind, statusCode?: number): string {
  if (kind === "timeout")
    return "request timed out (the server may still have processed it)";
  if (kind === "transport") return "could not reach AnhurDB";
  if (kind === "unavailable") return "service temporarily unavailable — retry";
  return statusCode !== undefined
    ? `AnhurDB request failed (HTTP ${statusCode})`
    : "AnhurDB request failed";
}

/** Raised when authentication fails (invalid API key, expired token). */
export class AnhurAuthError extends AnhurError {
  constructor(message: string, statusCode?: number) {
    super(message, statusCode);
    this.name = "AnhurAuthError";
  }
}

/** Raised when a request is malformed — by the server (HTTP 400/422/404) or by
 * the SDK's own client-side guards BEFORE the request is sent.
 *
 * Junior Tip [why `kind` is a parameter here, 2026-09-14]: with only
 * `(message, statusCode)`, a client-side rejection had no status to hand over,
 * so `kindForStatus(undefined)` classified it `"transport"` — "never reached
 * the server" — and `"transport"` is RETRYABLE. A caller with a retry loop
 * would therefore replay a query that is structurally impossible, forever,
 * because the SDK told it the failure was a network blip. Passing
 * `"invalid_request"` explicitly makes a locally-rejected query carry the exact
 * shape a server 400 carries (`kind` `"invalid_request"`, `retryable` false),
 * minus a `statusCode` it honestly does not have — one catch block, one
 * meaning. Same pattern `AnhurConnectionError` already uses below. */
export class AnhurQueryError extends AnhurError {
  constructor(message: string, statusCode?: number, kind?: AnhurErrorKind) {
    super(message, statusCode, kind);
    this.name = "AnhurQueryError";
  }
}

/**
 * The ONE error a local argument refusal becomes: `AnhurQueryError`, HTTP 400,
 * kind `invalid_request`, not retryable — no request was sent.
 *
 * Junior Tip [why a helper and not `new Error(...)`, 2026-12-13, S7 F03]: a
 * plain `Error` has no `kind`, so a caller's `catch (e) { if (e instanceof
 * AnhurError) ... }` let it fall through and be swallowed or rethrown as
 * "unknown"; a bare `AnhurError` with no status classified as `transport`, which
 * is RETRYABLE, so a retry loop replayed a call that can never succeed. The 400
 * makes a local refusal look exactly like the server's own 400 for the same
 * mistake (Go `*APIError` clientSide 400, Python `AnhurQueryError(400)`).
 *
 * @param message - What to fix, naming the method and argument. Never a secret.
 */
export function invalidArgumentError(message: string): AnhurQueryError {
  return new AnhurQueryError(message, 400);
}

/**
 * A 500 whose JSON body says `"error": "content_integrity"`: the stored
 * content failed its integrity check (`GET /records/{id}/content`).
 *
 * Kind `server`, status 500, but `retryable` is FALSE and `code` is
 * `"content_integrity"` — the one exception to "status >= 500 is retryable"
 * (SDK_ERROR_CONTRACT.md, 2026-12-13 amendment). Parity: Go `ErrContentIntegrity`
 * / `APIError.Code`, Python `.code`.
 *
 * Junior Tip [why permanent, 2026-12-13, S7 F01]: the bytes on disk do not
 * match their checksum. Asking again reads the SAME bytes and fails the SAME
 * way; a retry loop would spin forever on data that needs an operator, and a
 * caller that treats it as a blip never learns the record is damaged.
 */
export class AnhurContentIntegrityError extends AnhurError {
  static readonly CODE = "content_integrity";
  readonly code = AnhurContentIntegrityError.CODE;

  /** @param requestPath - Path WITHOUT the query string (no credentials). */
  constructor(requestPath: string) {
    super(
      `Content failed integrity verification (HTTP 500): ${requestPath}`,
      500,
      "server",
      false,
    );
    this.name = "AnhurContentIntegrityError";
  }
}

/** Raised when the SDK cannot reach the AnhurDB server. */
export class AnhurConnectionError extends AnhurError {
  constructor(message: string, statusCode?: number, kind: AnhurErrorKind = "transport") {
    super(message, statusCode, kind);
    this.name = "AnhurConnectionError";
  }
}

/** Raised by `waitForUpload` when the upload did not reach a terminal status
 * within the timeout. Parity: Go `ErrUploadWaitTimeout` / Python
 * `AnhurUploadWaitTimeout`. */
export class AnhurUploadWaitTimeout extends AnhurError {
  constructor(message: string) {
    super(message);
    this.name = "AnhurUploadWaitTimeout";
  }
}

/** Raised by `waitForExport` when the job did not reach a terminal status
 * within the timeout. Parity: Go `ErrExportWaitTimeout` / Python
 * `AnhurExportWaitTimeout`. */
export class AnhurExportWaitTimeout extends AnhurError {
  constructor(message: string) {
    super(message);
    this.name = "AnhurExportWaitTimeout";
  }
}

/** Raised when AnhurDB refuses a write because the target session already
 * holds its maximum number of records (ADR-0033). Parity: Go
 * `*SessionRecordLimitError` / `ErrSessionRecordLimit`, Python
 * `AnhurSessionRecordLimitError`.
 *
 * Recognised by the structured 409 body ONLY: `code: "session_record_limit"`
 * plus `limit`/`count`/`session_uuid`, which the server always sends
 * (`handler/service_bridge.go:109-125`, none omitempty). Since 4.0.0 the three
 * fields are non-nullable and the old sentence-only 409 is a plain conflict.
 *
 * Junior Tip [non-retryable is not "drop it"]: repeating the same write into
 * the same session gets the same refusal until the cap changes server-side, so
 * `retryable` is false. A caller that must not lose the write keeps it and
 * retries LATER; writing it into another session to dodge the cap would merge
 * two conversations. It extends `AnhurError` (what every 409 already was), so
 * existing `instanceof AnhurError` / `statusCode === 409` checks keep working. */
export class AnhurSessionRecordLimitError extends AnhurError {
  static readonly CODE = "session_record_limit";
  readonly code = AnhurSessionRecordLimitError.CODE;
  readonly sessionUuid: string;
  readonly limit: number;
  readonly count: number;
  readonly serverMessage: string;

  constructor(
    message: string,
    details: {
      sessionUuid: string;
      limit: number;
      count: number;
      serverMessage: string;
    },
  ) {
    super(message, 409, "conflict");
    this.name = "AnhurSessionRecordLimitError";
    this.sessionUuid = details.sessionUuid;
    this.limit = details.limit;
    this.count = details.count;
    this.serverMessage = details.serverMessage;
  }
}

/** A 2xx answer that is not the route's JSON object envelope (4.0.0).
 *
 * Kind `"server"`, no status code. `route` is the route TEMPLATE (e.g.
 * `/api/v1/chats/{uuid}`) and `key` the list key the envelope must carry. The
 * message is byte-identical to Go `*UnexpectedResponseError` and Python
 * `AnhurUnexpectedResponseError`. Rule and routes: `envelope.ts`. */
export class AnhurUnexpectedResponseError extends AnhurError {
  readonly route: string;
  readonly key: string;

  constructor(route: string, key: string) {
    super(`unexpected response from GET ${route}: expected a JSON object with "${key}"`, undefined, "server");
    this.name = "AnhurUnexpectedResponseError";
    this.route = route;
    this.key = key;
  }
}
