# Go SDK Changelog

## Unreleased

Changes on the tree after the `v2/golang/v4.2.0` tag. The version constant still
says 4.2.0; no tag carries these yet.

### Changed — explicit score 0 means "unjudged" (2026-12-18; same rule in Python and TypeScript)
- `WithCreateScore(0)` / `WithScore(0)` now put `score: 0` AND `weight: 0.5` on the wire (the
  engine's unjudged value prior). Before, an explicit 0 sent `weight: 0.0` and the engine stored it
  as given, so the record sat in the narrowest vector band until the next recompute. Scores >= 1
  and an OMITTED score (default 5, weight 0.5) are unchanged. Rule: `weightSeedForScore`.
- Why it exists: aggregate writers never judge salience, and the default 5 gave summaries
  V = 0.444, below the unjudged prior 0.5; they now pass 0.

### Added (after 4.2.0, already on main)
- `WithAcervoAsOf("YYYY-MM-DD")`: the L4 acervo reference day (`acervo_as_of`, ADR-0049 §9),
  only with `public_library` / `library_all`; refused locally (400) on other scopes or a bad day.
- `AcervoProvenance.SourceURL`, `ValidFrom`, `ValidTo` (`source_url`, `valid_from`, `valid_to`)
  on the L4 provenance.

### Fixed — error contract (S7 batch, 2026-12-13; same behaviour in Python and TypeScript)
- **`content_integrity` is permanent (F01).** A 500 `{"error":"content_integrity"}` is still an
  `*APIError` (500, kind `server`) but now carries `Code == client.ContentIntegrityCode`, matches
  `errors.Is(err, client.ErrContentIntegrity)` and has `Retryable() == false`. Every other 5xx is
  unchanged (retryable).
- **Caller cancellation is not a timeout (F02).** A cancelled `ctx` (`context.Canceled`) is a
  `*TransportError` of kind `transport`, `Retryable() == false`, message
  `<op>: request cancelled by the caller`, and `errors.Is(err, context.Canceled)` stays true. It
  no longer matches `ErrConnectionFail`. A deadline (`context.DeadlineExceeded`,
  `http.Client.Timeout`) stays kind `timeout`, retryable. `WaitForUpload` now wraps the ctx error
  the same way `WaitForExport` does (it returned the raw `ctx.Err()`).
- **Local argument refusals are typed (F03).** These now return the client-side `*APIError`
  (400, `invalid_request`, not retryable, message `INVALID_PARAM: <Method>: ...`) instead of a bare
  `fmt.Errorf` or sentinel: `Add` with no open session or empty text, `Create` (empty session or
  content), `Get` / `GetGrounding` (id <= 0), `Update` with `score`, `SetScore` out of 1..10,
  `UploadFile` chat without session or episodic, `ManifestSession` / `ListChat` /
  `GetSessionHistory` / `GetSessionClusters` without a uuid, `AppendMainIDs` / `AppendRelatedIDs` /
  `LinkConsolidated` (id <= 0), `Search` / `SmartSearch` / `SearchByType` with an empty query or
  type. The empty-text sites still match `errors.Is(err, ErrEmptyInput)`; only `err ==
  ErrEmptyInput` (never the contract) is now false. `ErrEmptyAPIKey` is the same single value (`==`
  still works) and is now a client-side `*APIError` 400. `*UnsupportedOptionError` gained `Kind()`
  (`invalid_request`), `Retryable()` (false) and `StatusCode()` (400).
- **Data race on the session state (F04).** `NewSession`, `OpenSession`, `CreateSession`,
  `SessionID`, `String`, `Add` and `SearchSession` now share a lock; `go test -race` was red.
- **Search temporal filters are sent (F05).** `WithAsOf` / `WithSince` / `WithUntil` on `Search`,
  `SearchSession`, `Recall` and the scope shortcuts now reach `POST /api/v1/search` as `as_of` /
  `since` / `until` (they were accepted and dropped). `as_of` with `since`/`until` is refused
  locally: `INVALID_PARAM: Search: as_of cannot be combined with since or until`.
- **Session uuid escaped in the path (F07).** `GetSessionHistory` / `GetSessionClusters` use
  `url.PathEscape`, like `ManifestSession` / `ListChat`.
- **Body-read failures are typed (F09).** A body that breaks off after the headers (reset, stall,
  deadline) is a `*TransportError` (kind `transport` or `timeout`) on the data routes and on
  `ClientAPI`, not a bare `fmt.Errorf("reading response body")`.

### Docs
- README: compile fixes for the config, core-calls, discovery, graph and entity examples; the
  error-handling example no longer drops errors without a type; sync model, timeouts and
  cancellation stated; temporal search filters documented.
- The 4.2.0 entry below used the Python names; it now names the Go API.

## 4.2.0 — 2026-12-06

Default endpoint is now `https://db.anhur.io` (was `https://anhurdb.yoven.ai`; both answer the same
data plane). `ANHUR_URL` / the `url` argument still override it.

### Added
- Client export (`CreateExport`, `ExportStatus`, `DownloadExport` with Range resume, `WaitForExport`) on `ClientAPI`, edge format, and the server `Retry-After` on `*ClientAPIError` (`RetryAfter`).
- `WithDescend()` search option over the memory pyramid (ADR-0041 F4), `SearchResult.Path`, `SearchOutcome.Index`, `RetrievalMeta.DescendUsed`.
- `document` memory type (ADR-0041 F1).
- L4 acervo (ADR-0048): scopes `public_library` and `library_all` (`SearchPublicLibrary`, `SearchLibraryAll`), `WithSpecializations` on search, `RetrievalMeta.RefusedSpecializations`, `RetrievalMeta.Acervo`, `SearchResult.ProvenanceDetail`, `GetAcervoSubscription`, `BatchReadContent` with `public_library`, typed `*AcervoReadOnlyError` (`acervo_read_only`).
- L4 page fields on the provenance (`page_start`, `page_end`, `has_page_image`, `page_prev`, `page_next`, `document_title`, `document_filename`) and a method to open one page (`GetAcervoPage`, variants `webp`, `thumb`, `text`).

### Fixed
- `X-Tenant-ID` bound is the composite store length, up to 133 characters (was 64).

## 4.1.0 — 2026-11-22

### Fixed — `errors.Is(err, ErrConnectionFail)` now fires

- `ErrConnectionFail` was declared and documented but never returned, so the
  README's `errors.Is(err, client.ErrConnectionFail)` branch never matched. A
  `*TransportError` of kind `transport` now unwraps to it (`Unwrap() []error`:
  sentinel + cause). Kind `timeout` does not match (the server may have
  processed the request); `errors.Is(err, context.DeadlineExceeded)` and
  `errors.As(err, &netErr)` on the cause keep working.
- Only `errors.Unwrap(transportErr)` (single-error unwrap) changes: it now
  returns nil, as for any multi-error; use `errors.Is` / `errors.As`.

### Docs — `Search` doc comment

- `Search` is the hybrid conceptual-RAG entry point (server-side embedding);
  `SmartSearch` is lexical only. The doc comment said the opposite.

### Docs — READMEs synced with the code (2026-11-22)

- `batch_read_content` / `BatchReadContent` / `batchReadContent`: the server cap
  is **100** ids per call (`too many IDs (max 100)`), not 1000 — the 1000
  `maxBatchSize` is for batch writes only. No SDK caps it locally.
- Every README now covers the same operations (search planes, typed create,
  get, merge-patch update, delete-by-file, typed errors, client-key API) and its
  samples compile against this tree.

### Changed — 401/403 on data routes keep the server's reason (identical in Go, Python and TypeScript)

- Every 401/403 from a data route is now `*AuthRefusedError{Status, Code,
  Detail, ErrorType}` instead of the bare `ErrUnauthorized`. `Code` is
  `body.error` verbatim, parsed whatever the Content-Type (the auth middleware
  answers `text/plain` with a JSON body). Predicates: `IsL1Only`,
  `IsChildSuspended`, `IsInsufficientScope` (prefix `insufficient scope`),
  `IsImpersonationRequired`, `IsInvalidKey`; constants `AuthCode*`.
- Backward compatible: `Unwrap` returns `ErrUnauthorized`, so
  `errors.Is(err, ErrUnauthorized)` is still true; `Kind()` is `auth`,
  `Retryable()` false. Only `err == ErrUnauthorized` (never the contract) is
  now false.
- Message with a code: `Authentication failed (HTTP <s>): <code>[: <detail>]`.
  Non-JSON body: unchanged (`authentication failed: invalid API key`).
- The refusal-envelope decoder is shared with `*ClientAPIError` and now reads
  field by field: a mistyped optional field (`"detail": 5`) no longer drops
  the code (Python/TypeScript already behaved this way).
- No gRPC transport exists in this SDK, so there is no gRPC mapping.

### Added — client-key API (ADR-0034), identical in Go, Python and TypeScript

- `NewClientAPI(clientKey, opts...)` and `*ClientAPI` for `/api/v1/client/*`:
  `CreateChild`, `ListChildren`, `SuspendChild`, `ResumeChild`, `ListTenants`,
  `ListChildTenants`, `CreateTenant`, `CreateChildTenant` (optional
  `AgentProfile{Config, MaxRPM *int}`), `Impersonate`, `ImpersonateChild`
  (`ImpersonateRequest{TenantID, Scope, L1Only, Description, TTL}` →
  `ImpersonatedKey`), `RevokeImpersonation`. Never sends `X-Tenant-ID`.
  Files `client/client_key*.go`; shapes taken from the AnhurDB handlers
  `server/handler/client_*.go` (branch `feat/phase1-client-children`).
- `*ClientAPIError` exposes the server code (`body.error`), `detail` and
  `error_type`; unwraps to the existing status sentinels. `child_limit` and
  `tenant_limit` are not retryable.
- Fail-closed impersonation echo: `ErrL1OnlyNotHonoured`,
  `ErrScopeNotHonoured` and `ErrUnexpectedResponse` via
  `*ClientAPIResponseError` (carries the minted `KeyID`).
- `newConnectionFromConfig` extracted from `NewMemory` (shared redirect guard
  for an injected `*http.Client`); `NewMemory` behaviour unchanged.

Server side: AnhurDB feat/metadata-merge-patch (ADR-0035). Same change in Go,
Python and TypeScript.

- **`Update` metadata semantics documented as RFC 7396 merge patch.** Keys
  present overwrite, a null value deletes the key, keys absent from the patch
  are untouched, nested objects merge, arrays are replaced whole. A non-object
  patch, or an update over stored metadata that is not a JSON object, is
  refused by the server with 400. Callers no longer need read-merge-write.
- **`metadata` may be a map[string]interface{}** besides the JSON string. It is encoded to
  the JSON string the REST handler decodes (`Metadata string`), keeping
  `nil` as `null` so a key can be deleted. NaN/Infinity are refused (JSON has neither). An unencodable value
  returns `*APIError` with `Kind() == KindInvalidRequest` before any request, message
  `INVALID_PARAM: Update: metadata cannot be encoded as JSON: <cause>`.
  Before this change a map[string]interface{} reached the wire as a nested object and the
  server answered 400. String metadata is sent byte-for-byte as before.
  New `client/record_metadata_patch.go`, tests `client/record_metadata_patch_test.go`.

## 4.0.0 — legacy removal (2026-11-21)

AnhurDB has exactly one server and no external clients, so every SDK branch that
existed only for an older server is removed. Identical removals ship in Go,
Python and TypeScript (all three at 4.0.0). Server evidence is AnhurDB `main`
(`server/`).

### Aligned across the three SDKs (identical behaviour, 2026-11-21)

- **Envelope rule on the eight listing routes.** `ListSessions`, `Recent`, `ManifestGlobal`, `ManifestSession`, `ListChat`, `SearchEntities`, `ListEntities`, `GetRecordEntities` require the JSON
  object envelope with its list key (`sessions` / `records` / `entities`); the
  value may be a list or `null` (`null` = zero rows). A bare array, an empty
  body, a missing key or a non-list value now raises `*UnexpectedResponseError` (`errors.Is(err, ErrUnexpectedResponse)`, `Kind() == KindServer`), new file `client/envelope.go`, message
  `unexpected response from GET <route template>: expected a JSON object with "<key>"`
  — byte-identical in all three. 3.x read several of these shapes as "no rows".
- **`GET /api/v1/profile` 404 fallback removed.** `Profile` no longer returns an
  empty "OSS mode" profile on 404; the route is mounted unconditionally
  (`server/router.go:136`), so a 404 surfaces as `ErrNotFound`.
- **Upload mode refusal.** An unknown upload mode (after trim + lower-case) is the typed invalid_request error, raised before any request, with one message in all three: `INVALID_PARAM: upload: mode '<value as given>' is not an upload mode (want chat|tenant_shared|client_shared)`.
- **Delete-by-file empty arguments.** A missing session (outside `tenant_shared`) or ingest-key prefix is the typed invalid_request error (status 400, not retryable, no request sent), message `INVALID_PARAM: <method>: <argument> is required`.
- **404 message.** Every HTTP 404 reads `Resource not found (HTTP 404): <path>` (API path, no base URL, no query), kind `not_found`, in all three.
- **L2 409 messages.** The tenant-library collision and the ambiguous upload status quote at most 500 characters of the server sentence in the message; the full sentence stays on the error object.
- **Parity nits (audit rows 19-21).** Go changes:
  - 404 is now `*NotFoundError{Status, Path}` (`StatusCode()`, `Kind() == KindNotFound`, `Retryable() == false`) instead of the bare `ErrNotFound`; `errors.Is(err, ErrNotFound)` still matches through `Unwrap`, but `err == ErrNotFound` is now false. `Error()` changed from `resource not found` to the shared message.
  - `TenantLibraryCollisionError.Error()` and `UploadStatusAmbiguousError.Error()` excerpt `ServerMessage` to 500 characters (field unchanged).
  - `DeleteFile` empty `sessionUUID` / `ingestKeyPrefix` and `UploadFile` unknown mode return the client-side `*APIError` (400) instead of `fmt.Errorf`; messages `INVALID_PARAM: DeleteFile: sessionUUID is required`, `INVALID_PARAM: DeleteFile: ingestKeyPrefix is required` (upload message below).
- **Session-record-limit message.** `SessionRecordLimitError.Error()` changed from `AnhurDB API error (HTTP 409): ...` to the shared layout below (other `*APIError` messages keep the Go `AnhurDB API error (HTTP N): <body>` format). The wire body is now decoded with pointers, so a missing/null/mistyped `limit`, `count` or `session_uuid` is a generic 409 `*APIError` instead of a typed refusal holding 0. Shared layout:
  `Conflict (HTTP 409): <server error, first 500 characters> (session record limit: session=<uuid>, limit=N, count=M)`.

### Removed

- **`Memory.UpdateConsolidateIDs`** — deprecated alias of `LinkConsolidated`
  (pre-2026-06-18 name).
- **`Memory.RecentMemories`** — deprecated alias of `Recent`.
- **`Memory.SearchWithSignals`** — deprecated alias of `SearchWithRetrieval`,
  announced in 3.0.0 as "removed in 4.0.0".
- **`models.StatusPending`** (`"pending"`, "Legacy (pre-v2)") — the server never
  writes record status `pending`; only `ExtractionStatus` uses that word
  (`service/ingest.go:233`, a different field).
- **`DeleteFileResult.RaftIndex`** — never serialised (`json:"-"`,
  `service/record_delete_file.go:42`); it could only read 0.
- **`Add` ingest-404 → `/records` "OSS fallback"** and the sticky
  `ingestAvailable` state. `POST /api/v1/ingest` is mounted unconditionally
  (`router.go:135`); a 404 is now returned as `ErrNotFound` and nothing is
  written through `/records`. The caller-pinned records path (`WithMode("regular")`,
  `WithScore`, `WithType`, `WithMetadata`) is unchanged.
- **Session-record-limit sentence matching** — the text prefix
  "session has reached the maximum of" and the "maximum of N records" number
  parse. The server always sends `code`, `limit`, `count`, `session_uuid`
  (`handler/service_bridge.go:81-82,109-125`, produced only by
  `service/record_session_cap.go:178`). A 409 without the code is an ordinary
  `*APIError`.
- **Tenant-library-collision sentence matching and the upload-400 branch.** The
  collision is `409 && code == "tenant_library_collision"` only
  (`handler/search_scope_request.go:35-43,109-118`; upload uses the same writer,
  `handler/upload.go:133-135`). Kept: the ambiguous-upload-status 409 sentence
  (the server sends no code for it) and the partial-delete 500 `partial:true`.
- **Bare-array response fallbacks** on `ListSessions`
  (`handler/record_session.go:135-142`), `Recent` (`record_session.go:455`),
  `ManifestGlobal` (`handler/search_aux.go:224`), `ManifestSession`
  (`record_session.go:305-311`), `ListChat` (`record_session.go:184`),
  `SearchEntities` (`handler/entity.go:254-257`) and `GetRecordEntities`
  (`entity.go:563-567`). A bare array is now a decode error. Kept:
  `"records": null` → empty slice, and an empty body → empty result.

### Changed

- **Module path → `github.com/Yoven/AnhurDB-SDK/v2/golang/v4`** (semantic import
  versioning: a v4 tag on the `/v3` path resolves to nothing). Migrate with
  `sed -i 's#golang/v3#golang/v4#g'` over your imports and `go.mod`.
- **`AddResult.Mode`** values: `"cloud"` → `"ingest"`, `"oss"` → `"records"`.
  The value names the door that ran (Add, Create, CreateInSession).
- **`SessionRecordLimitError.Limit` and `.Count` are `int`** (were `*int`), and
  `SessionUUID` is always the server's. `Error()` is
  `AnhurDB API error (HTTP 409): <server sentence> (session record limit: session=<uuid>, limit=<N>, count=<M>)`
  — byte-identical in the three SDKs; no "unknown" placeholders.
- **`TenantLibraryCollisionError.Status`** is always 409.
- `client.Version` = `4.0.0` (User-Agent `AnhurSDK-Golang/4.0.0`).
- Internal: `client.go` (1046 lines), `types.go` and `parity.go` were split by
  domain (`add.go`, `create.go`, `sessions.go`, `manifest.go`, `entities.go`,
  `record_links.go`, `record_type_counts.go`, `search_session.go` and their
  `*_types.go`). No exported name changed except the removals above.

### Migration

| 3.x | 4.0.0 |
|---|---|
| `import ".../v2/golang/v3/..."` | `import ".../v2/golang/v4/..."` |
| `mem.UpdateConsolidateIDs(ctx, ids, parent)` | `mem.LinkConsolidated(ctx, ids, parent)` |
| `mem.RecentMemories(ctx, n)` | `mem.Recent(ctx, n)` |
| `mem.SearchWithSignals(ctx, q, s, opts...)` | `mem.SearchWithRetrieval(ctx, q, s, opts...)` |
| `result.Mode == "cloud"` / `"oss"` | `result.Mode == "ingest"` / `"records"` |
| `*limitErr.Limit`, `*limitErr.Count` | `limitErr.Limit`, `limitErr.Count` |
| `models.StatusPending` | (none — never written by the server) |
| `deleteResult.RaftIndex` | (none — never sent by the server) |

## Shipped in 4.0.0 — delete-by-file `alternative_sessions`, deprecated `raft_index`, tenant id validation (2026-11-20)

Go, Python and TypeScript ship it together (branch `fix/sdk-audit-gaps`).

- **New:** `DeleteFileResult.Purge bool` — server's always-sent `purge` flag
  (true = gone for good on the shared plane, false = restorable tombstone); it
  was silently dropped on decode.
- **New:** `DeleteFileResult.AlternativeSessions []FileSessionCandidate` and type
  `client.FileSessionCandidate{SessionUUID, MatchedCount, RootChecksum, RootFilename}`
  — the server's zero-match diagnostic (sessions of the same store that hold the
  prefix); it was silently dropped on decode.
- **Deprecated:** `DeleteFileResult.RaftIndex`. The server never serialises it
  (`json:"-"`), so it was always 0. Kept so existing code compiles; removed in
  the next major. Same decision in all three SDKs. **Done in 4.0.0** (removed).
- **Behaviour change:** an invalid `WithTenantID` value (outside `[A-Za-z0-9_-]`
  or over 64 chars — the server's identifier rule) used to be DROPPED silently,
  which made a master-key call land on the `default` tenant. Every call now
  returns an invalid_request `*APIError` (`INVALID_PARAM: tenant_id ...`) before
  any request is sent. Also enforced for a value set directly on
  `HTTPConnection.TenantID`.

## Shipped in 4.0.0 — by-id scope for the L2 tenant library (2026-11-20, ADR-0029)

Additive (variadic options; existing call sites compile unchanged). Go, Python
and TypeScript ship it together. Server: AnhurDB `fix/l2-lib-scope`.

- **New:** `client.RecordScope` (`RecordScopeSessions`, `RecordScopeTenantShared`,
  `RecordScopeTenantSharedLegacy`, `RecordScopeClientShared`) and
  `client.WithRecordScope(...)`, accepted by `Get`, `ReadContent`, `GetContext`,
  `GetGrounding`, `BatchReadContent`, `Update`, `Delete`, `Supersede` and
  `UploadStatus` (sent as `?scope=`). No option = unchanged request. `shared_all`
  and unknown values are refused locally (invalid_request).
- **New:** `client.TenantSharedScopeForHit(uuid)` — `tenant_shared` when the hit's
  uuid ends in `_lib`, else `tenant_shared_legacy`; `client.UploadStatusScope(mode, session)`.
- **Upload plane travels to the status poll:** `UploadResult.Scope` (SDK-filled,
  not on the wire) and `WaitUploadOptions.Scope`. New typed
  `*UploadStatusAmbiguousError` / `ErrUploadStatusAmbiguous` for the server's
  409 "file upload in more than one plane".
- **Behaviour change:** `WaitForUpload` now returns at once on a non-retryable
  error (auth, invalid scope, ambiguity, collision) instead of polling it until
  the timeout — parity with Python and TypeScript, which already re-raised.
- **Delete-by-file:** `WithDeleteFileScope(tenant_shared|client_shared)`
  (session optional with tenant_shared), `DeleteFileResult.Legs []DeleteFileLeg`,
  and `*LibraryDeletePartialError` / `ErrLibraryDeletePartial` (HTTP 500
  `partial:true`, every leg kept, retryable — the server delete is idempotent).
- **New typed refusal:** `*TenantLibraryCollisionError` /
  `ErrTenantLibraryCollision`: HTTP 409 `"code": "tenant_library_collision"` on
  every door, upload included (server 4574c4d). Classified by the code first
  (`client.TenantLibraryCollisionCode`); the sentence is a fallback only for a
  body without a code (older servers, incl. their 400 on upload). Non-retryable;
  the session-record-limit 409 is checked first and stays distinct. An
  unreadable tenant registry (503, upload too) stays the plain unavailable
  `*APIError`.
- **Moved (house 300-line cut, bodies unchanged apart from the scope):**
  by-id reads to `client/record_by_id.go`, writes to `client/record_mutate.go`,
  upload to `client/upload.go`, out of `client.go`/`parity.go`. Tests:
  `client/record_scope_test.go`, `client/scope_errors_test.go`.

## Shipped in 4.0.0 — typed session-record-limit refusal (2026-11-20, ADR-0033)

Additive; no version number assigned yet (not published). Go, Python and
TypeScript ship it together.

- **New:** `client.SessionRecordLimitError` + sentinel `client.ErrSessionRecordLimit`. Raised when a write hits a session that already holds its
  maximum number of records — `SessionUUID`, `Limit *int`, `Count *int`, `ServerMessage`; `Kind()` conflict, `Retryable()` false, `StatusCode()` 409. `Unwrap()` returns both the sentinel and the original `*APIError`, so `errors.As(err, &apiErr)` with `StatusCode == 409` keeps matching.
- **Both server generations recognised:** new servers send HTTP 409 with
  `code: "session_record_limit"` plus `limit`/`count`/`session_uuid`; old
  servers send only `{"error": "session has reached the maximum of N records"}`.
  Missing fields are null (never a fake zero); `limit` is read back from the
  server's own sentence when the field is absent. Any other 409 keeps the
  generic error.
- **Non-retryable**, and that does not mean "drop it": keep the write and
  retry later; never write it into another session to dodge the cap.
- **No gRPC path:** the SDK has no gRPC transport; the gRPC form of the
  contract (ResourceExhausted / legacy AlreadyExists) is documented in
  `v2/SDK_ERROR_CONTRACT.md` for any future transport.
- Code: `client/response.go` (split out of `connection.go`, house 300-line cut) and `client/session_limit.go`; tests in `client/session_limit_test.go`.

## 3.0.0 — SDK parity: nineteen discarded options, two lying return types, three dead models (2026-09-14)

The release that stops the Go SDK compiling calls it does not honour. Every
breaking change below removes surface that was already broken: a parameter that
was thrown away, a struct field the server has never sent, a return type that
structurally could not carry the server's answer. All of it fails at COMPILE
time, which is the point — the old code compiled and lied.

Authority for every verdict: the handler source, plus a read-only live call
against production on 2026-09-14 (writes only into a disposable `paridade-`
session, deleted afterwards and proven empty with `GET /api/v1/chats/{uuid}`
returning `count: 0`).

> **Install pins are NOT bumped in this release.** `README.md` still points at a
> published tag, because `3.0.0` is not published yet.

### BREAKING — sixteen methods no longer accept `opts ...ReadOption`

They never honoured them. Each wrote `_ = opts` and sent a request the option
could not have changed, and `SearchOption` being a type ALIAS of `ReadOption`
meant EVERY option compiled at EVERY read call site. A silently-discarded option
is a lie the caller cannot detect; a compile error is a lie they cannot ignore.

`ListSessions`, `GetContext`, `ReadContent`, `Recent`, `RecentMemories`,
`BatchReadContent`, `UploadStatus`, `ListEntities`, `SearchEntities`,
`EntityGraph`, `EntityTimeline`, `GetRecordEntities`, `GetSessionHistory`,
`ListChat`, `GetGrounding`, and `Profile` (see below).

In each case the parameter the caller wanted was either not parsed by the
endpoint at all, or already a positional argument. Migration: delete the option
from the call; it was doing nothing.

`ListSessions` deliberately does NOT gain a limit: it pages to exhaustion via
`next_offset`, so a caller `WithLimit` would be ambiguous between page size and
total cap and would silently truncate the tenant.

### BREAKING — `GetSessionClusters` gained two parameters the server always honoured

```go
GetSessionClusters(ctx, sessionUUID string, eps float64, minPoints int) ([]byte, error)
```

`eps` and `min` have been parsed by the handler since the endpoint shipped and
were unreachable from Go. Pass `0` for either to let the server keep its own
tuned defaults (0.45 / 3) — the SDK omits the key rather than restating them.

### BREAKING — `SmartSearch` returns a typed envelope, not `[]byte`

```go
SmartSearch(ctx, query string, sessions []string, limit int, opts ...ReadOption) (*SmartSearchResponse, error)
```

New `SmartSearchResponse` / `SmartSearchHit` in `client/smart_search_types.go`.

`Results` is genuinely **nullable**: the handler marshals a Go slice and a nil
slice serialises as JSON `null`, so the ordinary "no matches" answer is
`"results": null` (live-confirmed). A nil `Results` means NO MATCHES, not
"absent", and ranging over it is safe.

`Relevance` is BM25 × cognitive decay — a LEXICAL score. It is **not** comparable
with the cosine `Similarity` on a hybrid `SearchResult`, and the hit is a flat
projection, not a `{record, similarity}` pair. Do not merge the two rankings.

### BREAKING — `SearchWithRetrieval` returns `*SearchOutcome`

```go
SearchWithRetrieval(ctx, query string, sessions []string, opts ...SearchOption) (*SearchOutcome, error)
```

The old `([]SearchResult, *RetrievalMeta, error)` tuple had no room for
`leg_scores`, which the server puts at the TOP level of the response as a sibling
of `retrieval`. The SDK compensated first by LOGGING that it was dropping them
and then by growing a fourth search method. `SearchOutcome{Results, Retrieval,
LegScores}` is field-for-field the TypeScript `SearchWithRetrievalResult` and the
Python `SearchResponse`, so all three arms now return one envelope from one
method.

Migration is two lines:

```go
results, meta, err := mem.SearchWithRetrieval(ctx, q, sessions) // before
outcome, err := mem.SearchWithRetrieval(ctx, q, sessions)       // after
// then outcome.Results / outcome.Retrieval / outcome.LegScores
```

`SearchWithSignals` is retained for one release as a `// Deprecated:` alias
delegating to `SearchWithRetrieval`, and is removed in 4.0.0 — one break, not
two. The runtime warning about dropped leg scores and the test asserting it are
gone: once nothing is dropped, a warning about dropping is a second lie.

Measured migration cost, not estimated: `grep -rn "SearchWithRetrieval("` across
the whole Anhur tree found one definition and two SDK test files — zero
production callers.

### BREAKING — phantom struct fields deleted

A declared field the server never sends is worse than a missing one: it makes an
unreachable branch read as a safety net.

| Type | Deleted | Added |
|---|---|---|
| `UploadResult` | `ID` | `Message`, `MIME`, `MIMEDetected`, `Extension`, `SizeBytes` |
| `UploadStatusResult` | `ID`, `Filename`, `Error` | `UUID`, `Type` |
| `ProfileResult` | `Tag`, `Status` | — (`Static`/`Dynamic`/`Stats` are now concrete structs, not maps) |
| `WalkResult` | `StartID`, `Depth` | `Truncated`; `Nodes` retyped to `[]models.Record` |
| `WalkNode` | the whole type | — |

`UploadStatusResult.Error` was load-bearing in the wrong direction: `WaitForUpload`
treated `Error != ""` as a terminal condition, a branch that could not fire. A
failed ingest is reported through `status`, and only through `status`.

`WalkNode` kept id / type / summary out of a fourteen-key record, so a caller who
walked the graph to read `weight`, `status` or `related_ids` got zeros and
concluded the records were unscored and unlinked.

`WalkResult.Truncated` is new because without it a capped traversal and a
genuinely small subgraph decode identically.

Note `ProfileStats.LastActive` really is `last_active`, while `SessionStats` uses
`last_activity`. Two handlers, two spellings, both real — do not "fix" either.

### BREAKING — three dead model types deleted

`models.CreateRequest`, `models.SearchResult` and `models.SessionStats`.
A tree-wide grep returned zero references before deletion: `client.Create` builds
its payload inline from `createConfig`, search returns the richer
`client.SearchResult`, and sessions return `client.SessionStats`.
`models/session.go` held nothing else and was removed. `models.Record` and
`models.MemoryType` are untouched — both are live.

### Added — `Profile` can read any container tag inside the tenant

```go
Profile(ctx context.Context, opts ...ProfileOption) (*ProfileResult, error)
WithProfileTag(tag string) ProfileOption
```

The tag is an IN-TENANT filter, never a tenant selector: the handler takes the
tenant from the auth middleware and uses `tag` only to narrow within it. Live
testing confirmed there is no cross-tenant reach and no wildcard (`*` is a
literal tag that matches nothing). Python already had this; Go and TypeScript
could not express a tag at all.

An unknown tag returns an **empty profile with HTTP 200**, not a 404 — that is
the server's answer and it is passed through verbatim. An absent tag is a
guaranteed 400, so the SDK refuses an empty tag before the request leaves.

`ProfileOption` is deliberately NOT `ReadOption`: the wide type carries ~20 knobs
of which exactly zero apply to this endpoint, and reusing it is how the sixteen
discarded-option sites happened.

### Added — `Walk` honours `as_of`, and refuses what the server drops

`Walk` keeps `opts ...ReadOption` and wires **`WithAsOf` only**. Live proof from
production: the same walk answered 8 nodes / 8 edges bare, **0 / 0** with
`as_of`, and **8 / 8** with `since` — i.e. `since` went over the wire, the server
answered 200, and the filter was dropped. `WithSince` / `WithUntil` and every
other option are now refused at call time.

`SearchByType` honours `WithKeyword` only; `SmartSearch` honours `WithTypeFilter`
and `WithScope` only. Everything else on those three methods is refused the same
way.

### Added — `ErrUnsupportedOption` and `*UnsupportedOptionError`

```
anhurdb: WithSince is not supported by Walk — POST /api/v1/walk honours as_of only
```

Naming the option, the method and what the endpoint does parse. Detect with
`errors.Is(err, ErrUnsupportedOption)`. Refusing at call time is the point: the
server answers 200 and drops it.

### Added — `WithCreateValidUntil`

Parity with TypeScript `CreateOptions.validUntil` and Python
`CreateRequest.valid_until`. `createConfig` carried only `validFrom`, so the same
three-language call wrote an open-ended record in Go and a bounded one
everywhere else. Delivered inside the metadata envelope, exactly like
`valid_from` — `service.createRecord` reads both keys out of metadata when the
dedicated input fields are empty, and the REST create route never fills them.

### Internal — files split by domain, not by size

`client/types.go` was 680 lines, far past the ~300-line house cut, so every
addition moved out first: `profile_types.go`, `upload_types.go`,
`smart_search_types.go`, `create_options.go`, `profile_options.go`,
`read_option_support.go`. `WalkResult` / `WalkEdge` moved into `graph_walk.go`,
next to the two methods that produce them.

### Internal — the tests that would have caught all of it

- `deleted_surface_test.go` compiles a corpus of deleted calls in a throwaway
  module and requires the build to FAIL **at every statement's own line number**.
  A substring check was tried first and a mutation that gave `Recent` its
  discarded `opts` back SURVIVED it, because the word "Recent" was still in the
  output from the `RecentMemories` line next to it.
- `wire_shape_test.go` asserts each response struct's JSON field set against the
  handler's key set in BOTH directions — a test that only checks the fields it
  already knows about cannot catch a phantom.
- `read_option_refusal_test.go` requires each refusal to happen before any
  request reaches the server, and a reflection check keeps the refusal sweep
  exhaustive against `searchConfig`.

## 2.1.0 — ADR-0031 search controls, one version constant, three parity fixes (2026-09-05)

First release where the Go, TypeScript and Python SDKs carry the SAME version.
All three previously claimed `2.1` in their User-Agent while their manifests said
`2.0.0` and their published tags were `2.0.17` / `2.0.18` / `2.0.20` — four
mutually inconsistent truths. `2.1.0` sits above every shipped tag and makes the
wire-visible claim true.

> **Install pins are NOT bumped in this release.** `README.md` still points at a
> published tag, because `2.1.0` is not published yet and a doc that pins an
> unpublished version is worse than a stale one.

### Added — the three ADR-0031 search controls

| Option | Wire field | Meaning |
|---|---|---|
| `WithSearchMode(mode)` | `mode` | `fast` / `balanced` / `semantic`; unset = server default (balanced) |
| `WithSemanticTimeoutMs(ms)` | `semantic_timeout_ms` | caps the Embed+HNSW wait; `0` = server default (700ms) |
| `WithDebugSignals()` | `debug_signals` | attaches per-hit signals and per-leg score distributions |

`WithSearchMode` is a distinct name from the pre-existing `WithMode`, which picks
the WRITE path for `Add` (`ingest` / `regular`). Two unrelated concepts.

An unrecognised mode is refused **client-side** with
`INVALID_PARAM: 'mode' "x" is not supported; use "fast", "balanced" or "semantic"`.
The server would silently normalise it to `balanced` and answer 200 — right for a
server (two ports, one behaviour), wrong for an SDK (a caller's typo must be
audible).

### Added — the richer response

- `SearchHitSignals` now carries all **13** server fields. The seven new ones —
  `hnsw_rank`, `bsq_rank`, `parquet_rank`, `fts5_rank`, `astar_rank`,
  `entity_jaccard_rank`, `active_leg_weight_sum` — are the un-folded view of the
  two already-fused ranks, plus the RRF denominator.
- `LegScoreSummary` and `SearchOutcome` are new. `leg_scores` is read from the
  **top level** of the response, where the server puts it on both ports — it is
  deliberately NOT a field of `RetrievalMeta`.
- `Memory.SearchWithSignals(ctx, query, sessions, opts...) (*SearchOutcome, error)`
  returns results + retrieval + leg scores in one struct. `Search` and
  `SearchWithRetrieval` keep their signatures and are now projections of it.

### Added — cross-VERSION safety (ADR-0031 amendment, 2026-09-05)

An additive proto field is compatible for the **parser**, not for the **promise**.
A server predating ADR-0031 drops `mode` into `unknownFields` and answers 200 with
balanced, possibly purely lexical, results — while the caller believes it asked
for strict semantics and that a 503 would have come otherwise.

The SDK now checks the **response**, which is the honest detector: a current
server always resolves `retrieval.mode`.

- `mode=semantic` + a server that did not echo `semantic` ⇒ the call **fails**
  with `SERVER_TOO_OLD: ...`, naming the server as the cause.
- `semantic_timeout_ms` / `debug_signals` / `mode=fast` ignored ⇒ a warning on the
  standard logger. They degrade without misrepresenting which records matched.
- **Exception, measured in the server:** for `scope=shared_all` the REST handler
  builds its `RetrievalMeta` by hand and leaves `mode` empty on purpose (two legs,
  no single honest mode). A current server is therefore indistinguishable from an
  old one there, so that one case warns instead of failing — a blanket fail-loud
  would have rejected every `shared_all` query against a healthy server.

No new environment variable and no new configuration knob: the detection is
derived from the response the server already sends.

### Added — `client.Version`

The SDK had no version symbol at all; the only runtime-observable version was a
string literal inside `setAuthHeaders`. `client.Version` (`2.1.0`) is now the
single source, and `client.UserAgent` is derived from it. A release bumps one line.

### Fixed

- **`Walk` / `WalkSemantic` sent `depth: 0`** when the caller passed a
  non-positive depth, while TypeScript sent `depth ?? 3` and Python defaulted to
  `3`. The same call in three languages produced three different requests, and the
  Go one came back looking like an empty graph. Now falls back to `3`.
- **Session-filter rejections are typed.** `normalizeSessionFilter` returned bare
  `fmt.Errorf` values, so callers had to match on text to tell "you sent something
  invalid" from "the network died". They are now `*APIError` with
  `StatusCode: 400`, `Kind() == KindInvalidRequest`, `Retryable() == false`. The
  message strings are **byte-identical** — they are pinned against the Python and
  TypeScript SDKs, so `APIError.Error()` renders a client-side rejection verbatim
  instead of wrapping it in `AnhurDB API error (HTTP 400): ...`.
- **Query builder parity.** `SelectFields`, `WhereEquals`, `Build` and `Execute`
  were missing next to the TypeScript and Python builders; `types.go` carried a
  doc comment naming the gap. (`SelectFields`, not `Select`: Go forbids a method
  and a field sharing a name, and renaming the exported `Select` field would break
  every literal.)
- **`go.mod` and `.tool-versions` no longer look contradictory.** `go 1.24` is the
  language floor imposed on consumers; `toolchain go1.26.0` is what the
  maintainers build with, matching `.tool-versions`. Both are now written down.

### Fixed — AST parity round, 2026-09-14 (2.1.0 held for these)

Two divergences found by the exhaustive live AST matrix (398 wire exchanges,
102/102 column x operator pairs asserted against the production router). Both
failed **silently**, which is why the release was held.

**BREAKING (compile-time) — `Memory.Query` no longer takes `...ReadOption`.**

```go
// BEFORE: compiled, and the option was thrown away at runtime
records, _ := mem.Query(ctx, req, client.WithAsOf("2026-03-15T12:00:00Z"))
// NOW:    compile error — the endpoint has no as-of surface to honour
records, _ := mem.Query(ctx, req)
```

The old signature ended in `opts ...ReadOption` and the body contained `_ = opts`.
`WithAsOf`, `WithSince`, `WithUntil` and `WithKeyword` compiled, were accepted,
and were discarded before the request was built — a caller who scoped a query to
a point in time silently received the **unscoped** query.

Why deletion and not honouring them (probed live, read-only, production router,
2026-09-14):

- `?as_of=`, `?since=`, `?until=`, `?q=` on the POST URL: identical count with
  and without, including a `since` in 2030 that would have emptied the page.
  `server/handler/record_query.go` reads the body and nothing else.
- `as_of` as a top-level body key: silently ignored (the grammar keeps four keys
  — `select`, `filters`, `sort`, `pagination` — and drops the rest).
- As-of is **not expressible as filters**. The server's real predicate
  (`server/database/list_record.go`, `GetRecordAsOf`) is `created_at <= T AND
  (valid_from IS NULL OR valid_from <= T) AND (valid_until IS NULL OR
  valid_until > T)` plus a supersede-chain unwind. The AST grammar has no `OR`,
  no `IS NULL`, no subquery. Measured on a tenant whose unfiltered page returns
  1000 rows: `valid_until $gt "2020-01-01T00:00:00Z"` → **0 rows**;
  `superseded_by $eq null` → **0 rows**, although every row the server returns
  already satisfies `superseded_by IS NULL`. A "best effort" translation would
  not under-scope the answer, it would annihilate it with HTTP 200.
- `since`/`until` alone *would* translate (`created_at $gte` / `$lte`, confirmed
  working live) and are still deliberately not wired: that is already a
  first-class filter, and a hidden second writer of the same column would
  silently `AND` against the caller's explicit `created_at` and return an empty
  page for a query that looks right.

Migration: drop the options, or express the window as what it is —
`NewQuery().Where("created_at", QueryOp{Gte: since, Lte: until})`. For a real
point-in-time read use `ManifestGlobal` / `ManifestSession`, which carry
`as_of` / `since` / `until` as query parameters and enforce the
as_of-XOR-since/until rule server-side. No caller in this repository passed an
option to `Query`, so nothing in-tree breaks.

**The empty-operator error now names the cause.** It used to read
`filter "type" has no operator: set one of Eq, Gt, ...` — and the commonest way
to reach it is `QueryOp{Eq: nil}`, a caller who *did* set `Eq` and is then told
to set `Eq`. The operator was not missing, it was erased by `omitempty`. New
text:

```text
query: filter "type": no operator survived encoding — every QueryOp field is
`omitempty`, so QueryOp{Eq: nil} marshals to {} exactly like QueryOp{}; set a
NON-NIL Eq, Gt, Gte, Lt, Lte or In. A literal $eq:null is unreachable from Go on
purpose: the server compiles it to `col = NULL`, which is never true, so it would
return 200 with zero rows for every input
```

Tests: `client/query_execute_test.go`. Each assertion was proven to bite by
reverting the fix (re-adding the variadic, restoring the old message, dropping
`omitempty` from `QueryOp.Eq`) and confirming the matching test fails.

### House-law splits (~300 lines, by DOMAIN)

`client.go` (1679 lines) and `types.go` (1042) were far past the cut and could not
be grown, so the touched domains moved out first:

- `client/search.go` — the search endpoints
- `client/search_types.go` — the search response types
- `client/search_options.go` — `ReadOption`/`SearchOption` and every `With*`
- `client/search_mode.go` — the mode enum, its validation, the cross-version guard
- `client/graph_walk.go` — `Walk` / `WalkSemantic`
- `client/query_builder.go` — the fluent AST builder
- `client/version.go` — `Version` / `UserAgent`
- `client/query_execute.go` — `Memory.Query`, the AST execute path (split out of `parity.go` on 2026-09-14, which was 532 lines and could not grow)

`client.go` is down to 1359 lines and `types.go` to 696; both remain scheduled
refactors, and neither grew in this change. `parity.go` went 532 → 474 on
2026-09-14 when the AST execute path moved out.

## Server-side behaviour change on `POST /api/v1/query` (2026-07-29, no SDK code changed)

**No SDK code changed. No REST route, request shape or response shape changed.**
What changed is on the server, and it can turn code that worked yesterday into an
HTTP 400 today. Only `Memory.Query` (`POST /api/v1/query`, the AST query surface)
is affected. Every other method is untouched.

### ⚠️ BREAKING FOR GO CALLERS — `client.QueryOp` can marshal to `{}`

`QueryOp` tags all six operator fields `omitempty`
(`v2/golang/client/types.go`), so an operator object with nothing set — or with
only a `nil`/empty value set — serialises to an **empty object**, which the server
now rejects:

```go
// All three marshal to {"filters":{"type":{}}} on the wire:
client.QueryOp{}                          // zero value
client.QueryOp{In: []interface{}{}}       // empty $in
client.QueryOp{Eq: nil}                   // explicit nil $eq

records, err := mem.Query(ctx, client.NewQuery().Where("type", client.QueryOp{}))
// BEFORE: HTTP 200 + an UNFILTERED page of the tenant (the predicate vanished).
// NOW:    HTTP 400 — filter "type" has no operator: use one of
//                    $eq, $gt, $gte, $lt, $lte, $in
```

Consequences to be aware of:

> **Correction (2026-07-29, same day, `v2/golang/v2.0.13`):** the first and
> third bullets below described the Go SDK as it stood when this entry was
> written (01:52 UTC+1) — about 9.5 hours before `client/query_validation.go`
> shipped at 11:31 UTC+1 (commit `68ebcc8`, tag `v2/golang/v2.0.13`), same
> calendar day. That commit added
> `QueryRequest.Validate()`, called by `Query()` before any request leaves the
> process, bringing Go to parity with Python's and TypeScript's client-side
> validation. The bullets are corrected in place below (marked **"as of
> v2.0.13"**) rather than deleted, since they remain an accurate record of the
> narrow window between the server change and the client-side fix.

- `QueryOp{In: []interface{}{}}` used to report the generic *"has no operator"*
  message, not the `$in`-specific one, because the empty slice was dropped
  before it reached the server. **As of v2.0.13:** `Validate()` checks for an
  empty `$in` list before the generic empty-operator check, so the Go SDK now
  returns the dedicated local error `query: filter "<field>": $in requires a
  non-empty list of values` — no round trip, no generic message. Guarding
  empty slices in caller code is no longer required to get the right message.
- `$eq: null` is currently **not expressible from Go**. The server accepts a null
  scalar, but `omitempty` erases it. Use Python/TypeScript or a hand-built JSON body
  if you need it. **Still true as of v2.0.13** — `Validate()` changes what gets
  rejected before sending, not `QueryOp`'s wire encoding, so this gap is
  unaffected by that fix.
  - **Amendment 2026-09-14 — this was mis-classified as a gap; Go is the SDK
    that is right.** The mechanical fact above is unchanged: `omitempty` erases
    a nil interface, so `QueryOp{Eq: nil}` is byte-identical to `QueryOp{}` and
    `$eq: null` cannot leave this SDK. What was wrong is calling that a
    deficiency. The server compiles `$eq: null` to `col = ?` bound to NULL, and
    `col = NULL` is never true in SQL. Measured live against the production
    router on 2026-09-14 (read-only): `{"superseded_by":{"$eq":null}}` answered
    **HTTP 200, count=0** on a tenant whose unfiltered page returns 1000 rows —
    every one of which satisfies `superseded_by IS NULL`. Python and TypeScript
    can put that predicate on the wire; what they have is not a capability, it
    is a way to write a query that can never match and never complains. Nothing
    to close here, and the earlier advice to "use Python/TypeScript or a
    hand-built JSON body if you need it" is **withdrawn** — needing it is the
    bug. Pinned by `TestQueryOpNilFieldsVanishOnTheWire`.
- Unlike the Python and TypeScript builders, `QueryRequest.Where` used to apply
  **no client-side column whitelist** and `Limit`/`Offset` used to apply **no
  range check** — a bad column name only failed at the server (400 `invalid
  filter field`), and an out-of-range limit or offset was silently adjusted
  server-side (see the last section) with nothing echoed back in the response.
  **As of v2.0.13:** `Validate()` checks `Filters` and `Sort` field names
  against the same column whitelist the server uses, and rejects a `limit`
  outside `[1, 1000]` or a negative `offset` with a named local error — both
  now fail before the request is built, matching Python/TypeScript. The
  server-side fallback behaviour described above is unchanged and still
  applies to any request that reaches it by another path (hand-built JSON, a
  `QueryRequest` built without going through `Validate()`, another SDK).

### Filter shapes that used to be silently dropped and now return 400

The old server **discarded** these and ran the query without the predicate. That
returned HTTP 200 with a **wider result set than you asked for** — wrong data
wearing a success status, which is far worse than an error. Each one is now a named
400 that says which filter and which operator is at fault:

| Payload | New 400 message |
|---|---|
| `{"type": "fact"}` (bare value, not an operator object) | `filter "type" must be an object of operators (e.g. {"$eq": value}), got a bare value` |
| `{"type": {}}` (empty operator object) | `filter "type" has no operator: use one of $eq, $gt, $gte, $lt, $lte, $in` |
| `{"type": {"$in": []}}` (empty `$in`) | `filter "type": $in requires a non-empty array of values` |
| `{"type": {"$like": "fac%"}}` (unknown operator — also `$neq`, `$nin`) | `filter "type": unsupported operator "$like" — supported operators are $eq, $gt, $gte, $lt, $lte, $in` |

Two related sharpenings on the same endpoint:

- **Non-scalar operator value** (`{"$eq": {"nested": 1}}`, `{"$eq": [1,2]}`) was a
  generic HTTP 500; it is now a named 400 telling you which filter is malformed.
- **Undecodable body**, and in particular `filters` sent as an *array* of
  `{field, op, value}` instead of an object keyed by column, still answers 400 and
  still keeps the stable `invalid json ast` message prefix — the message now shows
  the expected shape.

### Truncated pages are now errors, not silent short reads

A row-scan or mid-iteration storage failure used to be logged and skipped, so the
endpoint answered **HTTP 200 with a shorter page** that no client could distinguish
from "there are no more records". It now answers **HTTP 500 with no records at
all**. Treat a 500 from `Query` as retryable, and never cache a `Query` result you
did not receive with a 200.

### How to tell whether you are affected

1. Find every `Memory.Query` / `NewQuery()` call site.
2. Look for an operator object that can end up empty — `QueryOp{}` built
   conditionally, a `$in` slice that can be empty, an `Eq` fed from a `nil`
   interface — and for any hand-built `QueryRequest`/JSON with a bare value or a
   `$neq`/`$nin`/`$like` operator.
3. Any of those returns `*client.APIError` with `StatusCode == 400` and a `Body` of
   `{"error": "<message above>"}` — **except** an empty `$in`, a disallowed
   filter/sort column, or an out-of-range `limit`/`offset`, which **as of
   v2.0.13** are caught by `QueryRequest.Validate()` before any request is
   sent: those return a plain `error` (not `*client.APIError`), so the
   `errors.As` check below falls through to the generic `err != nil` branch
   instead — check for that first if you need to distinguish "never left the
   process" from "the server said no":

```go
records, queryError := mem.Query(ctx, request)
var apiError *client.APIError
if errors.As(queryError, &apiError) && apiError.StatusCode == 400 {
    // Malformed filter. The body names the offending field and operator.
}
```

**What to do:** if the 400 fires, the query was never doing what the code claimed —
decide what the predicate should have been and write it explicitly. Skip the filter
entirely (omit the key) when you genuinely want no predicate; do not send an empty
operator object to mean "match everything".

### Deliberately unchanged — do not expect these to fail either

These remain accept-and-ignore, and this release does **not** turn them into errors:

- `Select` is parsed but never projected; the full record always comes back.
- An unrecognised sort `order` silently falls back to `DESC`.
- A `limit` of `0` or less falls back to the default of 50, a `limit` above 1000 is
  capped at 1000, and a negative `offset` falls back to 0 — none of it echoed in the
  response, so the adjustment is undetectable from the client.
- Zero hits still come back on the wire as `"records": null` (`Query` normalises
  that to an empty slice).
- Archived records stay hidden unless you filter on `archived` explicitly.
- A `semantic_search` block inside `filters` is still accepted and skipped
  server-side. It has never contributed to the result and still does not.

## 2.0.2

_Generated at 2026-07-15T01:21:22Z from `v2/golang/v2.0.1` → `HEAD`_
_(heading corrected 2026-09-05: this shipped long ago — 2.0.13+ is tagged — and
"Unreleased" was reading as a live section eleven patch releases later.)_

- fix(sdk): searchEntities sends q=; docs use organization not org (be79a07)
- docs: document Query Builder in Python, Go, and TypeScript SDKs (1ae72c8)
- feat(sdk): add session_id to ingest across ALL THREE SDKs + plugin (parity) (e603b94)
- refactor(sdk): make all 3 SDKs transparent HTTP transports (Go/Py/TS parity) (af90706)
- feat(sdk): AppendRelatedIDs across all 3 SDKs, mirroring AppendMainIDs (parity #13) (97c19c4)
- fix(sdk): search_by_type reads the correct 'records' envelope key (all 3 SDKs) (eb3324f)
- fix(sdk,go): add weight+score to v2/golang models.Record (parity) (4eb343e)
- fix(sdk): recent() returns the FULL typed record across Go/Python/TS (60a676c)
- fix(sdk): unify SearchResult to nested {record, similarity} across Go/Python/TS (8cde735)
- fix(sdk): align Go/Python/TS parity — recent route, session_uuid, typed search (ea4be89)
- feat(sdk): WalkSemantic goal-directed target across Go/Py/TS (parity) (9d393c2)
- feat(plugins): dogfood AnhurDB as Claude Code LTM + SDK hardening/parity (c28f109)
- fix(sdk-go): ListSessions não falha mais em tenant vazia (empty-sessions crash) (1a4a47b)
- test(sdk-go): live e2e proving Add score/type persistence + robust readback (c6e39ef)
- fix(sdk-go): idempotent retry for transient cluster errors on writes (9644349)
- fix(sdk-go): Memory.Add functional options (WithScore/WithType/WithMetadata) (28bf732)
- fix(go): ReadContent must not unwrap a JSON {"content":...} envelope (a82d860)
- feat(sdk): Go/Python/TS parity — new methods + metadata corruption fix (db580ec)
- feat: SDK fixes — Python AnhurClient, Go randomHex/timeout, TS CI, PyPI publish (907de0b)
- feat: so many fixes (0e74900)
- feat: mcp integration (ba6a991)

## 2.0.1

- Initial v2 release: unified `Memory` API parity across Python, TypeScript, and Go.
- Open Beta default endpoint: `https://anhurdb.yoven.ai`.
- Full MCP-aligned surface: search, query AST, manifests, entities, uploads, temporal versioning.

