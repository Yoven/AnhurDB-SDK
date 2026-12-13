/**
 * AnhurDB TypeScript SDK
 *
 * Dead-simple memory for AI agents — with the full power of a
 * cognitive knowledge graph when you need it.
 *
 * @example
 * ```ts
 * import { Memory, sessionsAll } from "anhurdb";
 *
 * const mem = new Memory({ apiKey: "anhur_xxx", url: "https://db.anhur.io" });
 * const sessionId = await mem.createSession();
 * await mem.add("I'm a data scientist at Google", { mode: "ingest", sessionId });
 * const results = await mem.search("what does this user do?", sessionsAll());
 *
 * // Entity knowledge graph
 * const entities = await mem.searchEntities("Google");
 * const graph = await mem.entityGraph(entities[0].id, 2);
 *
 * // Batch operations
 * const contents = await mem.batchReadContent([1, 2, 3]);
 *
 * // File upload
 * const upload = await mem.uploadFile("doc.pdf", base64Content);
 * const status = await mem.uploadStatus(upload.id);
 * ```
 *
 * @packageDocumentation
 */

export { Memory } from "./memory.js";
export { HttpClient } from "./client.js";
export { QueryBuilder } from "./query.js";
// Version of this SDK, as sent in the `User-Agent` header.
export { SDK_VERSION, USER_AGENT } from "./version.js";
// Session filter (ADR-0014) — every search takes a mandatory `sessions`.
export {
  MAX_SESSION_FILTER_UUIDS,
  SESSION_WILDCARD,
  normalizeSessions,
  sessionsAll,
} from "./sessionFilter.js";
export type {
  // Constructor
  MemoryOptions,
  MemoryType,
  MemoryStatus,
  // Core methods
  AddOptions,
  AddResult,
  AddRecordSummary,
  CreateSessionOptions,
  CreateOptions,
  SearchOptions,
  SearchPayload,
  SearchScope,
  SearchResult,
  SearchHitSignals,
  RelatedNode,
  PathNode,
  AcervoProvenance,
  AcervoLegMeta,
  AcervoSubscription,
  AcervoPage,
  AcervoPageVariant,
  RetrievalMeta,
  // ADR-0031 search controls and signals
  SearchMode,
  LegScoreSummary,
  SearchWithRetrievalResult,
  // searchByType answers WITHOUT a similarity — see TypeListingResult.
  TypeListingResult,
  // GET /api/v1/search/smart envelope (flat lexical rows, not SearchResult).
  SmartSearchHit,
  SmartSearchResponse,
  // GET /api/v1/profile — three CLOSED blocks, no open index signature.
  ProfileResult,
  ProfileStatic,
  ProfileDynamic,
  ProfileStats,
  // Extended
  MemoryRecord,
  WalkResult,
  // A walk edge is {source, target} and nothing else.
  WalkEdge,
  WalkTarget,
  WalkSemanticOptions,
  ContextResult,
  SessionStats,
  // AST query engine
  AstQuery,
  QueryOperator,
  QueryFilterCondition,
  QuerySortClause,
  QueryPagination,
  QueryResult,
  // Manifest / list_chat / count_by_type
  ManifestResult,
  ManifestGlobalOptions,
  ManifestSessionOptions,
  ListChatResult,
  ListChatOptions,
  // Grounding
  GroundingResult,
  GroundingTarget,
  GroundingAnchor,
  GroundingConsolidation,
  // Entity knowledge graph
  EntityRecord,
  EntityEdge,
  EntityGraphResult,
  EntityTimelineResult,
  UpsertEntityOptions,
  UpsertEntityEdgeOptions,
  // File upload
  UploadResult,
  UploadStatusResult,
  // Batch
  BatchUpdateResult,
  // Delete file (whole ingested document)
  DeleteFileOptions,
  DeleteFileResult,
  DeleteFileLeg,
  FileSessionCandidate,
  // Failure classification carried by every AnhurError
  AnhurErrorKind,
} from "./types.js";
// Query-string shape accepted by HttpClient's read verbs — needed by anyone
// who types a wrapper around `HttpClient.get`/`delete`.
export type { QueryParams } from "./client.js";
export {
  AnhurError,
  AnhurAuthError,
  AnhurQueryError,
  AnhurConnectionError,
  // Thrown by `waitForUpload`; it was unreachable, so callers could not
  // `instanceof` the one error the upload wait can produce.
  AnhurUploadWaitTimeout,
} from "./types.js";
// Typed per-session record cap refusal (ADR-0033). Exported from errors.ts
// directly so the oversized types.ts does not grow.
export { AnhurSessionRecordLimitError, AnhurUnexpectedResponseError } from "./errors.js";
// A 500 `content_integrity`: typed, `code` exposed, NOT retryable (S7 F01, 2026-12-13).
export { AnhurContentIntegrityError } from "./errors.js";
// L2 tenant library (ADR-0029): by-id scope and its typed refusals. Exported
// from their own modules so the oversized types.ts does not grow.
export {
  RECORD_SCOPES,
  tenantSharedScopeForHit,
  uploadStatusScope,
} from "./recordScope.js";
export type { BatchContentOptions, BatchContentScope, ByIdOptions, RecordScope } from "./recordScope.js";
// ADR-0048 L4 acervo: scope names (read-only, asked for by name) and the typed write refusal.
export { SEARCH_SCOPE_LIBRARY_ALL, SEARCH_SCOPE_PUBLIC_LIBRARY } from "./acervoScopes.js";
export type { MetadataPatch } from "./recordMetadataPatch.js";
export type { EntitiesListPage } from "./entitiesApi.js";
export {
  AnhurAcervoReadOnlyError,
  AnhurTenantLibraryCollisionError,
  AnhurUploadStatusAmbiguousError,
  AnhurLibraryDeletePartialError,
} from "./scopeErrors.js";
// Client-key surface (ADR-0034): child clients, tenants with an agent
// profile, scoped/l1_only impersonation, revoke. Parity: Go NewClientAPI,
// Python ClientAPI.
export { ClientAPI } from "./clientKeyApi.js";
export {
  KEY_SCOPE_ADMIN,
  KEY_SCOPE_WRITE,
  KEY_SCOPE_READ_ONLY,
} from "./clientKeyTypes.js";
export type {
  AgentProfile,
  ChildClient,
  ChildStatus,
  ClientAPIOptions,
  ClientTenant,
  CreateTenantRequest,
  ImpersonateRequest,
  ImpersonatedKey,
  KeyScope,
  RevokeResult,
} from "./clientKeyTypes.js";
export { AnhurClientAPIError, AnhurClientAPIResponseError } from "./clientKeyErrors.js";
// Client export (ADR-0038): package and edge formats. Parity: Go
// CreateExport/ExportStatus/DownloadExport/WaitForExport, Python create_export & co.
export {
  EXPORT_STATUS_QUEUED,
  EXPORT_STATUS_RUNNING,
  EXPORT_STATUS_SUCCEEDED,
  EXPORT_STATUS_FAILED,
  EXPORT_STATUS_EXPIRED,
  isExportTerminal,
  newExportRequest,
} from "./clientKeyExportTypes.js";
export type {
  ExportDownload,
  ExportFormat,
  ExportJobStatus,
  ExportRequest,
  ExportScope,
  WaitExportOptions,
} from "./clientKeyExportTypes.js";
export { AnhurExportWaitTimeout } from "./errors.js";
// Typed 401/403 refusal carrying the server's code (extends AnhurAuthError).
export {
  AnhurAuthRefusedError,
  AUTH_CODE_L1_ONLY,
  AUTH_CODE_CHILD_SUSPENDED,
  AUTH_CODE_INSUFFICIENT_SCOPE_PREFIX,
  AUTH_CODE_IMPERSONATION_REQUIRED,
  AUTH_CODE_INVALID_KEY,
} from "./authErrors.js";
