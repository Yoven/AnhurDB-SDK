# AnhurDB SDK v2 — Cognitive Memory for AI Agents

**3 lines. That's all you need.**

```python
from anhurdb import Memory, sessions_all

async with Memory(api_key="anhur_xxx", url="https://db.anhur.io") as mem:
    session_id = await mem.create_session()
    await mem.add(
        "I'm a data scientist at Google working on NLP",
        mode="ingest",
        session_id=session_id,
    )
    context = await mem.search("what does this user do?", sessions_all())
```

Available in **Python**, **TypeScript**, and **Go**. Same API. Same endpoints. Zero heavy dependencies.

> **Alpha, by invitation:** request access at https://anhur.io/#beta. Once invited, create an API key in [ControlPlane](https://app.anhur.io/app), then point every SDK at `https://db.anhur.io` (now the default).

---

## Install

Packages ship on **[GitHub Releases](https://github.com/Yoven/AnhurDB-SDK/releases)** (Yoven).

```bash
# Python — wheel from the Python SDK release assets
pip install \
  https://github.com/Yoven/AnhurDB-SDK/releases/download/v2/python/v4.2.0/anhurdb-4.2.0-py3-none-any.whl

# TypeScript — tarball from the TypeScript SDK release assets
npm install \
  https://github.com/Yoven/AnhurDB-SDK/releases/download/v2/typescript/v4.2.0/anhurdb-4.2.0.tgz

# Go — module tag v2/golang/vX.Y.Z on this repo
go get github.com/Yoven/AnhurDB-SDK/v2/golang/v4@v4.2.0
```

> Pin versions to the tag you want on the [releases page](https://github.com/Yoven/AnhurDB-SDK/releases).
> The three SDKs ship the SAME number; this tree is **4.2.0** (Go `client.Version`,
> Python `anhurdb.__version__`, TypeScript `SDK_VERSION`). `4.1.0` (2026-11-22) is
> the previous release of all three.
>
> **The Go module path is `/v4` since 4.0.0** (it was `/v3` in 3.x). The path carries
> TWO `v2`-looking segments: `github.com/Yoven/AnhurDB-SDK/v2/golang/v4`. The first `v2`
> is this repository's directory layout and never changes; the trailing suffix is the Go
> major version. Bumping only the version — `.../golang/v3@v4.2.0` — does not resolve,
> because Go refuses a v4+ version on a module path without the matching major suffix.
>
> **4.0.0 was breaking in all three languages (legacy removal):** every old-server
> fallback and deprecated alias is gone, and `AddResult.mode` is `"ingest"` / `"records"`.
> 3.0.x was breaking too (`create()` takes the session first, typed responses, entity
> graph default depth 1). Read each SDK's `CHANGELOG.md` before upgrading.

---

## How It Works

**Write path — ask once:** do you already know the exact typed atom (`type` + content)?

| Answer | SDK | MCP | REST | What you get |
|--------|-----|-----|------|--------------|
| **No** — raw chat/notes | `add(text)` plain | `ingest_memory` | `POST /ingest` | episodic + async satellites (LLM billed) |
| **Yes** — typed atom | `create(...)` | `create_memory` | `POST /records` | exactly 1 record (embed only) |

**Trap:** `add` with pinned `type` / `score` / `metadata` skips ingest → `/records`. Never call both for the same turn.

```
Your App                         AnhurDB
========                         =======

mem.add("text")                  PLATFORM PATH (default write)
    |  POST /api/v1/ingest
    +-------------------------->  Write 1 episodic now
    <--------------------------+  Return episodic id
                                  └─ async: extraction agent → satellites
                                     (LLM + embed tokens billed)

mem.create(typed...)             CALLER PATH
    |  POST /api/v1/records
    +-------------------------->  Write exactly 1 typed record
    <--------------------------+  No extraction LLM
                                  └─ async: enrichment embed only

mem.search("query", sessions_all())   # sessions REQUIRED; default scope=sessions
    |  POST /api/v1/search
    +-------------------------->  Hybrid search on one memory plane
    <--------------------------+  Ranked results (+ provenance on shared scopes)

mem.search_tenant_shared(...)    # Shared Data specialty docs
mem.search_client_shared(...)
mem.search_shared(...)           # both shared planes (shared_all)
```

**Read path — `sessions` is mandatory (ADR-0014).** Every search method takes an
explicit session filter: `sessions_all()` / `sessionsAll()` / `client.SessionsAll()`
for "every session in scope", or a list of uuids for specific chats. Omitting it, or
passing an empty list, is an **HTTP 400** — never a silent search across everything.
The old singular `uuid` field is gone with no compatibility adapter. Full grammar and
error messages: [`docs/api/REST_API.md`](docs/api/REST_API.md#session-filter-adr-0014).

---

## Full API Reference

All 3 SDKs share the same methods. Names follow each language's convention.

### Core Methods

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `create_session()` | Register a write session (required before ingest/create) | POST /api/v1/sessions |
| `add(text, mode="ingest")` | **Default raw write:** episodic + async extraction (LLM+embed billed). Requires session. Pins → create path | POST /api/v1/ingest |
| `create(...)` | **Typed atom only:** one record, no extraction (embed only) | POST /api/v1/records |
| `search(query, sessions, scope=sessions)` | **Hybrid plane search — the default for conceptual RAG.** Vector + lexical + SimHash, RRF-fused and cognitively reranked | POST /api/v1/search |
| `profile()` | Get structured user profile | GET /api/v1/profile |

### Search & Discovery

Every method in this table takes `sessions` as a **required** argument.

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `search_sessions(query, sessions)` | Chat sessions only (`scope=sessions`) | POST /api/v1/search |
| `search_tenant_shared(query, sessions)` | Tenant Shared Data library | POST /api/v1/search |
| `search_client_shared(query, sessions)` | Client-wide Shared Data library | POST /api/v1/search |
| `search_shared(query, sessions)` | Both shared planes (`scope=shared_all`) | POST /api/v1/search |
| `search_by_type(type, sessions)` | Type filter in tenant store only — **not** a Shared Data plane switch | GET /api/v1/search/type |
| `smart_search(query, sessions, scope=sessions)` | **Purely lexical** — BM25 over Parquet + FTS5 over the summary, fused by RRF. **No vector enters this path.** Use it for keyword/identifier lookups, not for conceptual RAG | GET /api/v1/search/smart |
| `recall(query, sessions, scope=sessions)` | Delegates to `search` (no server-side recall endpoint); the 4-way fan-out lives in the MCP server | POST /api/v1/search |
| `search_session(query, session_uuid)` | Sugar for `search(query, [session_uuid])` | POST /api/v1/search |
| `recent(limit)` | Most recent memories — not a search endpoint, no `sessions` | GET /api/v1/recent |

**Scope planes:** `sessions` (default) \| `tenant_shared` \| `client_shared` \| `shared_all`.
Invalid values → HTTP 400. `POST /api/v1/search/global` remains a deprecated alias of
`/search` and validates `sessions` identically.

**Session filter:** `sessions_all()` = every session in the plane; `["uuid-a","uuid-b"]`
= exactly those (max 1000). Absent, empty, or `["*","uuid-a"]` → HTTP 400.

### Graph Traversal

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `walk(seed_id, depth)` | BFS graph traversal | POST /api/v1/walk |
| `walk_semantic(seed_id, …)` | **Advanced:** goal-directed walk from a seed — not day-to-day RAG (prefer `search` / `recall`) | POST /api/v1/walk/semantic |
| `get_context(record_id)` | Get record + 1-hop neighbors | GET /api/v1/records/{id}/topology |

**Power tools (not default RAG):** SDK `query()` / `QueryBuilder` (MCP `query(ast=)` or `query(instructions=)`) and `walk_semantic` (MCP `walk_graph(mode=cost)`) are for exact filters and seed-directed graph walks. For “what do we know about X?” use `search` (hybrid) or `recall` with `scope`.

> **`smart_search` is not the conceptual-RAG entry point** — a previous version of this table
> said it was. `GET /api/v1/search/smart` is BM25 + FTS5 fused by RRF and no vector enters it
> (`handler/search_scope_smart.go`, `handler/search_fusion.go`). A query whose wording does not
> overlap the stored text returns nothing, quietly. The ControlPlane Cognitive Map proxy moved
> off `search/smart` onto `POST /api/v1/search` on 2026-08-18 for exactly this reason
> (`AnhurControlPlane/AnhurDBControlServer/main.go` (symbol-level; line numbers drift)). Reach for `smart_search` when
> you want a literal term match — an identifier, an error string, a name.

> **`POST /api/v1/query` got stricter on 2026-07-28.** An unknown operator, a bare
> value where an operator object was expected, an empty operator object `{}`, and an
> empty `$in` are now **400 with a named message** — all four used to be dropped in
> silence, turning a filtered query into an unfiltered listing. A row-scan failure now
> returns 500 instead of a 200 with a truncated page. Go SDK callers: `QueryOp{}` and
> `QueryOp{In: []interface{}{}}` both marshal to `{}` and now fail. Details and the
> correct filter shape: [`docs/api/REST_API.md`](docs/api/REST_API.md#post-apiv1query--structured-ast-query).

### Record CRUD

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `read_content(record_id)` | Full content payload of a record | GET /api/v1/records/{id}/content |
| `update(record_id, ...)` | Modify record fields — **raises on `score`** (see below). `metadata` is an RFC 7396 merge patch (ADR-0035): null deletes a key, unnamed keys stay | PATCH /api/v1/records/{id} |
| `set_score(record_id, score)` | Set importance 1-10 durably | POST /api/v1/records/set-score |
| `delete(record_id)` | **Soft-delete** — archives the record (`archived=1`, `status='deleted'`), hidden from reads, not erased | DELETE /api/v1/records/{id} |

### Batch Operations

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `batch_read_content(ids)` | Fetch content for up to 100 records in one call (server: 400 `too many IDs (max 100)` above that; the SDKs do not cap) | POST /api/v1/records/batch-content |
| `batch_update_status(ids, status)` | Bulk status update (consolidated, archived, etc.) | PATCH /api/v1/records/mark-consolidated |

### Entity Knowledge Graph (Layer 2)

> **Entity ≠ record type.**  
> `record.type` (`episodic`, `fact`, `decision`, …) classifies the **memory node**.  
> An **entity** is a named real-world node (`person`, `organization`, `location`, `product`, `concept`, `event`) for **cross-cutting search**.  
> Linking a record to an entity (`link_record_entity`) is the “tag”; the entity itself is the registry entry. Use `organization`, not `org`.

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `search_entities(query)` | Search named entities (people, orgs, concepts) | GET /api/v1/entities |
| `upsert_entity(name, type)` | Create or update an entity (idempotent) | POST /api/v1/entities |
| `entity_graph(entity_id, depth)` | BFS traversal of entity relationships | GET /api/v1/entities/{id}/graph |
| `entity_timeline(entity_id)` | Temporal history of entity relationships | GET /api/v1/entities/{id}/timeline |
| `upsert_entity_edge(src, dst, rel)` | Create/update typed relationship between entities | POST /api/v1/entities/edges |
| `link_record_entity(rec_id, ent_id)` | Cross-layer link: memory record to entity | POST /api/v1/entities/link |
| `get_record_entities(record_id)` | Get entities linked to a record | GET /api/v1/records/{id}/entities |

### File Upload

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `upload_file(filename, content)` | Upload document for async ingestion (PDF, images, etc.) | POST /api/v1/upload |
| `upload_status(record_id)` | Poll file ingestion status | GET /api/v1/upload/{id}/status |

The upload response key is **`record_id`** (the server does not send `id`). Poll with
that value: `upload.record_id` (Python — `UploadResult` is a typed model, not a dict),
`upload.record_id` (TypeScript), `upload.RecordID` or `upload.UploadID()` (Go — the same
value, no fallback; zero means the response carried no `record_id`). Pass `upload.scope`
(Go `client.WithRecordScope(upload.Scope)`) so the poll looks in the plane the file landed in.

**Upload the ORIGINAL document — never pre-split it.** AnhurDB splits each document
itself into chapters and excerpts and builds the graph between them, so a whole PDF
(up to 100 MB) yields one tree with citations to the real section. Pieces cut by the
client (`nr12_(parte_7_de_34).txt`, `manual_part_3_of_8.pdf`, `guia_p03.pdf`) would
become unrelated documents with no tree and no graph between them; since 2026-11-23
the server refuses such names with **HTTP 422** (gRPC `InvalidArgument`).

### Temporal Versioning

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `supersede(old_id, new_id)` | Mark old record as superseded by new one | POST /api/v1/records/supersede |

### Session Management

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `create_session()` | Register a write session (required before ingest/create/upload) | POST /api/v1/sessions |
| `session_id` | Current session ID | — |
| `container_tag` | Recall/profile aggregation tag (derived from API key or `user_id`) | — |
| `list_sessions()` | List all sessions with stats | GET /api/v1/sessions/stats |
| `get_session_history(uuid)` | Paginated full-text session history | GET /api/v1/sessions/{uuid}/history |
| `get_session_clusters(uuid)` | Thematic clusters within a session | GET /api/v1/sessions/{uuid}/clusters |

### Client key API (ADR-0034, since 4.1.0)

A separate handle, built from a **client key** (kind=client), never a tenant
key: Go `client.NewClientAPI(key)`, Python `ClientAPI(key)`, TypeScript
`new ClientAPI({ clientKey })`. It never sends `X-Tenant-ID`. Names below are
Python; Go is PascalCase, TypeScript camelCase.

| Method | What it does | Endpoint |
|--------|-------------|----------|
| `create_child(external_ref)` | Create or confirm a child client (idempotent per ref: 201 then 200, same id) | POST /api/v1/client/children |
| `list_children()` | The caller's children | GET /api/v1/client/children |
| `suspend_child(id)` / `resume_child(id)` | Absolute status; a suspended child's tokens get 403 `child_suspended` | POST /api/v1/client/children/{child_id}/suspend · /resume |
| `list_tenants()` / `list_child_tenants(id)` | Tenant ids owned by the caller / by a child | GET /api/v1/client/tenants · /children/{child_id}/tenants |
| `create_tenant(...)` / `create_child_tenant(id, ...)` | Create or confirm a tenant, optional agent profile (`config`, `max_rpm`) | POST /api/v1/client/tenants · /children/{child_id}/tenants |
| `impersonate(...)` / `impersonate_child(id, ...)` | Mint a short-lived token with `scope`, `l1_only`, TTL; **read the echoed scope/l1_only** (the SDK fails closed on a weaker echo) | POST /api/v1/client/impersonate · /children/{child_id}/impersonate |
| `revoke_impersonation(key_id)` | Revoke a token of the caller or of one of its children | POST /api/v1/client/impersonate/revoke |

Refusals carry the server code (`body.error`): Go `*ClientAPIError.Code`,
Python/TypeScript `AnhurClientAPIError.code`. The server may LOWER a requested scope
without an error: always read the echoed `scope` / `l1_only` on the minted token. The
SDKs fail closed (`l1_only_not_honoured` / `scope_not_honoured`, carrying the minted
`key_id` so you can revoke it) when the echo is weaker than requested.

### Errors (same contract in the three SDKs)

| Situation | Go | Python | TypeScript |
|---|---|---|---|
| 401/403, with the server's `code` + predicates (`is_l1_only`, `is_child_suspended`, `is_insufficient_scope`, `is_impersonation_required`, `is_invalid_key`) | `*client.AuthRefusedError` (`errors.Is(err, client.ErrUnauthorized)` stays true) | `AnhurAuthRefusedError(AnhurAuthError)` | `AnhurAuthRefusedError extends AnhurAuthError` |
| 409 `session_record_limit` (full session; non-retryable — keep the data, retry later, never switch session) | `*client.SessionRecordLimitError` | `AnhurSessionRecordLimitError` | `AnhurSessionRecordLimitError` |
| 409 `tenant_library_collision` | `*client.TenantLibraryCollisionError` | `AnhurTenantLibraryCollisionError` | `AnhurTenantLibraryCollisionError` |
| Client key API refusal | `*client.ClientAPIError` | `AnhurClientAPIError` | `AnhurClientAPIError` |

Every error carries `kind` and `retryable`; no SDK retries on its own. Details:
[`v2/SDK_ERROR_CONTRACT.md`](v2/SDK_ERROR_CONTRACT.md) and each SDK's README.

---

### Methods not in the tables above

The tables list the main surface. The remaining public methods (`get`, `health`, `list_chat`, `list_entities`,
`manifest_global`, `manifest_session`, `count_by_type`, `list_types`, `link_consolidated`, `append_*`,
`wait_for_upload`, `search_with_retrieval`, `create_in_session`, `open_session`/`new_session`, `delete_file`,
`get_grounding`, `forget`, Python `from_api_key` / `from_client_key`, and the `ClientAPI` export methods) are
documented per language in the [Python](v2/python/README.md#additional-methods),
[TypeScript](v2/typescript/README.md#additional-methods) and [Go](v2/golang/README.md#additional-methods)
READMEs; `v2/PARITY_SPEC.md` is the full cross-language list.


## Examples by Language

### Python

```python
from anhurdb import Memory, sessions_all

async with Memory(api_key="anhur_xxx") as mem:
    session_id = await mem.create_session()
    # Core — session-first writes
    result = await mem.add("I'm a senior engineer. I prefer Go over Python.", mode="ingest", session_id=session_id)
    # Reads — `sessions` is required (ADR-0014)
    results = await mem.search("what language does this user prefer?", sessions_all())
    profile = await mem.profile()

    # Search planes: scope = sessions (default) | tenant_shared | client_shared | shared_all
    docs = await mem.search("refund policy", sessions_all(), scope="tenant_shared")

    # Search & discovery
    facts = await mem.search_by_type("fact", sessions_all(), limit=50)
    smart = await mem.smart_search("engineering experience", sessions_all(), limit=10)
    latest = await mem.recent(limit=5)   # not a search endpoint — no sessions

    # Graph traversal
    graph = await mem.walk(start_id=42, depth=3)
    semantic = await mem.walk_semantic(start_id=42, depth=3)
    context = await mem.get_context(record_id=42)
    content = await mem.read_content(record_id=42)

    # Entity knowledge graph
    entities = await mem.search_entities(query="Google")
    entity = await mem.upsert_entity("Google", entity_type="organization")
    graph = await mem.entity_graph(entity.id, depth=2)   # EntityGraphResult, not a dict
    timeline = await mem.entity_timeline(entity.id)
    await mem.upsert_entity_edge(1, 2, "works_at", confidence=0.95)
    await mem.link_record_entity(42, entity.id, role="mentions")
    linked = await mem.get_record_entities(42)

    # Batch operations
    contents = await mem.batch_read_content([1, 2, 3])   # max 100 ids per call
    await mem.batch_update_status([10, 11], status="archived")

    # File upload
    upload = await mem.upload_file(
        "report.pdf", pdf_bytes,
        session_id=session_id, linked_episodic_id=episodic_id,
    )
    status = await mem.upload_status(upload.record_id, scope=upload.scope)

    # Temporal versioning
    await mem.supersede(old_id=42, new_id=99)

    # Sessions — create_session registers on the server (session-first writes)
    session_id = await mem.create_session()
    sessions = await mem.list_sessions()
    history = await mem.get_session_history(session_id, limit=50)
    clusters = await mem.get_session_clusters(session_id)
    print(mem.session_id, mem.container_tag)

    # Mutate
    await mem.update(42, summary="Updated summary")
    # metadata is an RFC 7396 merge patch: named keys change, None deletes a key
    await mem.update(42, metadata={"reviewed": True, "draft_of": None})
    await mem.set_score(42, 8)  # score is NOT accepted by update — see the note at the end
    await mem.delete(42)
    await mem.delete_file(session_id, "3f2a9c0d1e4b5a67")  # every record of one uploaded file

    # AST query (QueryBuilder)
    from anhurdb.query import QueryBuilder
    qb = QueryBuilder().where(type="risk", score__gte=7).limit(20)
    records = await mem.query(qb, session_uuid="session-uuid")
```

### TypeScript

```typescript
import { Memory, sessionsAll } from 'anhurdb';

const mem = new Memory({ apiKey: 'anhur_xxx', url: 'https://db.anhur.io' });

// Core — session-first writes
const sessionId = await mem.createSession();
const result = await mem.add("I'm a senior engineer.", {
  mode: 'ingest',
  sessionId,
});
// Reads — `sessions` is required (ADR-0014)
const results = await mem.search("what language?", sessionsAll());
const profile = await mem.profile();

// Search planes: scope = sessions (default) | tenant_shared | client_shared | shared_all
const docs = await mem.search("refund policy", sessionsAll(), { scope: "tenant_shared" });

// Extended search
const facts = await mem.searchByType("fact", sessionsAll(), 50);
const smart = await mem.smartSearch("engineering", sessionsAll(), 10);
const latest = await mem.recent(5);   // not a search endpoint — no sessions

// Graph traversal
const graph = await mem.walk(42, 3);
const semantic = await mem.walkSemantic(42, 3);
const ctx = await mem.getContext(42);
const content = await mem.readContent(42);

// Entity knowledge graph
const entities = await mem.searchEntities("Google");
const entity = await mem.upsertEntity("Google", { entityType: "organization" });
const entityGraph = await mem.entityGraph(entity.id, 2);
const timeline = await mem.entityTimeline(entity.id);
await mem.upsertEntityEdge(1, 2, "works_at", { confidence: 0.95 });
await mem.linkRecordEntity(42, entity.id, "mentions");
const linked = await mem.getRecordEntities(42);

// Batch operations
const contents = await mem.batchReadContent([1, 2, 3]); // max 100 ids per call
await mem.batchUpdateStatus([10, 11], "archived");

// File upload
const upload = await mem.uploadFile("report.pdf", fileBytes, {
  sessionId, linkedEpisodicId: episodicId,
});
const status = await mem.uploadStatus(upload.record_id!, { scope: upload.scope });

// Temporal versioning
await mem.supersede(42, 99);

// Sessions
const sessions = await mem.listSessions();
const history = await mem.getSessionHistory("session-uuid");
const clusters = await mem.getSessionClusters("session-uuid");
// Local rotate only — register with createSession({ sessionId }) or openSession()
await mem.newSession();

// AST query (QueryBuilder)
import { QueryBuilder } from "anhurdb";
const { records } = await new QueryBuilder()
  .where("type", "$eq", "risk")
  .where("score", "$gte", 7)
  .limit(20)
  .execute(mem);

// Mutate
await mem.update(42, { summary: "Updated" });
// metadata is an RFC 7396 merge patch: named keys change, null deletes a key
await mem.update(42, { metadata: { reviewed: true, draft_of: null } });
await mem.setScore(42, 8);
await mem.delete(42);
await mem.deleteFile(sessionId, "3f2a9c0d1e4b5a67"); // every record of one uploaded file
```

### Go

```go
package main

import (
    "context"
    "fmt"
    anhurdb "github.com/Yoven/AnhurDB-SDK/v2/golang/v4"
    "github.com/Yoven/AnhurDB-SDK/v2/golang/v4/client"
)

func main() {
    ctx := context.Background()
    var rawBytes []byte    // file content to upload
    var episodicID int64   // episodic record the upload is linked to

    // Connect
    mem := anhurdb.NewMemory("anhur_xxx",
        anhurdb.WithURL("https://db.anhur.io"),
    )
    // or: anhurdb.NewMemory("key", anhurdb.WithUserID("user-123"))

    // Core — session-first writes
    sessionID, _ := mem.CreateSession(ctx)
    result, _ := mem.Add(ctx, "I'm a senior engineer.",
        anhurdb.WithMode("ingest"),
        anhurdb.WithSessionID(sessionID),
    )
    // Reads — sessions is required (ADR-0014)
    hits, _ := mem.Search(ctx, "what language?", client.SessionsAll())
    profile, _ := mem.Profile(ctx)

    // Extended search
    facts, _ := mem.SearchByType(ctx, "fact", client.SessionsAll(), 50)
    smart, _ := mem.SmartSearch(ctx, "engineering", client.SessionsAll(), 10)
    latest, _ := mem.Recent(ctx, 5) // not a search endpoint — no sessions
    // Search planes: sessions (default) | tenant_shared | client_shared | shared_all
    docs, _ := mem.Search(ctx, "refund policy", client.SessionsAll(), client.WithScope("tenant_shared"))

    // Graph traversal
    graph, _ := mem.Walk(ctx, 42, 3)
    semantic, _ := mem.WalkSemantic(ctx, 42, 3)
    topo, _ := mem.GetContext(ctx, 42)
    content, _ := mem.ReadContent(ctx, 42)

    // Entity knowledge graph
    entities, _ := mem.SearchEntities(ctx, "Google", "", 20)
    entity, _ := mem.UpsertEntity(ctx, "Google", "organization", "", nil)
    entityGraph, _ := mem.EntityGraph(ctx, entity.ID, 2)
    timeline, _ := mem.EntityTimeline(ctx, entity.ID)
    _ = mem.UpsertEntityEdge(ctx, 1, 2, "works_at",
        client.WithConfidence(0.95))
    _ = mem.LinkRecordEntity(ctx, 42, entity.ID, "mentions")
    linked, _ := mem.GetRecordEntities(ctx, 42)

    // Batch operations
    contents, _ := mem.BatchReadContent(ctx, []int64{1, 2, 3}) // max 100 ids per call
    _ = mem.BatchUpdateStatus(ctx, []int64{10, 11}, "archived")

    // File upload
    upload, _ := mem.UploadFile(ctx, "report.pdf", rawBytes, sessionID, episodicID)
    status, _ := mem.UploadStatus(ctx, upload.RecordID, client.WithRecordScope(upload.Scope))

    // Temporal versioning
    _ = mem.Supersede(ctx, 42, 99)

    // Sessions
    sessions, _ := mem.ListSessions(ctx)
    history, _ := mem.GetSessionHistory(ctx, "session-uuid", 50, 0)
    clusters, _ := mem.GetSessionClusters(ctx, "session-uuid", 0, 0) // 0, 0 = server defaults
    // Local rotate only — register with CreateSession(WithCreateSessionID) or OpenSession
    _ = mem.NewSession()
    fmt.Println(mem.SessionID(), mem.ContainerTag())

    // AST query (NewQuery fluent builder)
    req := client.NewQuery().
        Where("type", client.QueryOp{Eq: "risk"}).
        Where("score", client.QueryOp{Gte: 7}).
        Limit(20)
    records, _ := mem.Query(ctx, req)

    // Mutate
    _ = mem.Update(ctx, 42, map[string]interface{}{"summary": "Updated"})
    // metadata is an RFC 7396 merge patch: named keys change, nil deletes a key
    _ = mem.Update(ctx, 42, map[string]interface{}{
        "metadata": map[string]interface{}{"reviewed": true, "draft_of": nil},
    })
    _ = mem.SetScore(ctx, 42, 8)
    _ = mem.Delete(ctx, 42)
    removed, _ := mem.DeleteFile(ctx, sessionID, "3f2a9c0d1e4b5a67") // every record of one uploaded file
    fmt.Println(result, hits, profile, docs, facts, smart, latest, graph, semantic, topo, content,
        entities, entityGraph, timeline, linked, contents, status, sessions, history, clusters, records, removed)
}
```

---

## Authentication

All SDKs use the `X-API-Key` header. Get your key from [ControlPlane](https://app.anhur.io/app).

For multi-tenant apps, the API key already contains the tenant scope. No extra configuration needed.

---

## Self-Hosted (OSS)

AnhurDB OSS runs as a single-node Docker container:

```bash
docker compose up -d
```

Then point the SDK to your local instance:

```python
async with Memory(url="http://localhost:8000", api_key="your-local-key") as mem:
    session_id = await mem.create_session()
    await mem.add("hello", mode="ingest", session_id=session_id)
```

OSS includes the REST API, search, and graph features. Cloud adds auto-extraction,
profiles, and managed cognitive processing.

---

## Memory Types

> These values are **`record.type` only**. Entity types (`person`, `organization`, …) are a separate Layer-2 whitelist — see [Entity Knowledge Graph](#entity-knowledge-graph-layer-2).

AnhurDB accepts 14 record types (`server/schema/generated_schema.go`, generated from
`AnhurCore/core.yaml`). An unlisted value on `POST /api/v1/records` is a 400
(`wrong type`); an empty `type` defaults to `episodic`.

| Type | Description | Example |
|------|-------------|---------|
| `episodic` | Raw conversation turns | "User asked about Redis" |
| `fact` | Verifiable information | "Senior engineer at Google" |
| `preference` | Likes, dislikes | "Prefers dark mode" |
| `decision` | Choices made | "Team chose PostgreSQL" |
| `task` | Action items | "Deploy auth service by Friday" |
| `risk` | Concerns, warnings | "No rollback strategy" |
| `emotion` | Feelings expressed | "Frustrated with build times" |
| `reasoning` | Chain of thought | "Chose Redis because..." |
| `idea` | Proposals | "Could use event sourcing" |
| `consolidated` | Agent-synthesized summary | (auto-created) |
| `hub` | Cross-session cluster | (auto-created) |
| `file` | Uploaded document root | (from file upload endpoint) |
| `router` | Top of the aggregation pyramid | (auto-created) |
| `document` | Per-file index node built over a library document (ADR-0041) | (auto-created) |

### The two edge axes: `related_ids` and `main_ids`

Records are linked on two axes, kept in separate columns so a query can ask for
one without the other.

`main_ids` is **vertical and points one layer up**:

```
satellite (fact/decision/…)  --main_ids-->  consolidated
consolidated                 --main_ids-->  hub
hub                          --main_ids-->  router
```

`related_ids` is **horizontal**: peers at the same level, plus — on an
aggregation node — its membership roster. A hub lists its member consolidated
records in `related_ids`; that is the one place a horizontal edge set names the
layer below it.

So an aggregation edge is written from **both ends, under different names**:
the consolidated record names its hub in `main_ids` (so a reader holding a
summary can climb), and the hub names its members in `related_ids` (so listing
a theme is a field read, not a reverse scan).

One relationship is deliberately *not* an edge: which records a summary
covers. Conversational turns never receive the child backlink — the chat spine
must not hang off a summary — so coverage is tracked as declared source ids in
the consolidated record's metadata, not in either edge column.

`file` and `router` are written by the platform (upload endpoint / cognitive agents).
The MCP write tools (`create_memory`, `update_memory`) expose only the 11 remaining
types; the MCP read tools (`search`, `list_records`) accept all 13 as a filter.

---

## Project Structure

```
AnhurDB-SDK/
+-- v2/
|   +-- python/              Python SDK (async, Pydantic models)
|   |   +-- anhurdb/
|   |   |   +-- client/      Memory client
|   |   |   +-- models/      Record and entity types
|   |   |   +-- query/       Query Builder
|   |   +-- pyproject.toml
|   |   +-- tests/
|   |
|   +-- typescript/          TypeScript SDK (zero runtime deps)
|   |   +-- src/
|   |   |   +-- memory.ts    Memory class (30+ methods)
|   |   |   +-- query.ts     QueryBuilder (AST-based DSL)
|   |   |   +-- client.ts    HTTP client (native fetch)
|   |   |   +-- types.ts     Public interfaces (errors live in errors.ts)
|   |   |   +-- index.ts     Public exports
|   |   +-- package.json     ESM + CJS dual output
|   |
|   +-- golang/              Go SDK (zero external deps)
|       +-- client/
|       |   +-- client.go    Memory struct + NewMemory (methods split by domain: add.go, search*.go, record_*.go, …)
|       |   +-- query_*.go   Memory.Query + NewQuery() AST builder
|       |   +-- client_key*.go ClientAPI (ADR-0034)
|       |   +-- connection.go REST HTTP client (stdlib only)
|       |   +-- errors.go    Typed errors and ErrorKind
|       +-- models/          Record and session types
|       +-- go.mod           github.com/Yoven/AnhurDB-SDK/v2/golang/v4
|
+-- docs/
|   +-- general/ARCHITECTURE.md
|   +-- api/REST_API.md
|   +-- claude/CLAUDE_ANHURDB_INTEGRATION.md
```

---

## Agent memory (Claude Code and Hermes plugins)

Two plugins give an agent **persistent long-term memory in AnhurDB**, automatically: they
recall a profile at session start and persist the conversation as it happens. You install
them once; there is nothing to call from your code.

| | Claude Code | Hermes Agent |
|---|---|---|
| **Directory** | [`v2/plugins/claude`](v2/plugins/claude) | [`v2/plugins/hermes-agent`](v2/plugins/hermes-agent) |
| **Install guide** | [INSTALL.md](v2/plugins/claude/INSTALL.md) | [INSTALL.md](v2/plugins/hermes-agent/INSTALL.md) |
| **Form** | Marketplace plugin + hooks, single static Go binary | Python `MemoryProvider` (`memory.provider: anhurdb`) |
| **Recall** | `SessionStart` hook injects `<anhur-memory>` | `prefetch()` returns the profile block |
| **Persist** | `Stop` / `SessionEnd` hooks | `sync_turn()` per turn |
| **Verify** | `sh scripts/anhur-memory-verify.sh` | `python3 verify.py` |

**Prove it works, don't assume it.** Each plugin ships a verifier that writes a real record
and reads it back, ending in one line: `MEMORY IS ALIVE` / `MEMORY IS DEAD: <reason>`. Run
the verifier — never the exit code of the engine itself, which is always `0` by design, so a
clean exit proves nothing.

### Never lose a memory

Both plugins implement the same durability rule, and a cross-language harness
([`v2/plugins/tests/parity`](v2/plugins/tests/parity)) fails the build if they drift apart:

1. **Write to AnhurDB, retrying up to 3 times.** A blip — leader election, reconnect, a 503
   during deploy — must not create local state. A definitive refusal (401, 409, 422) is not
   retried: the server answered, and the answer will not change.
2. **Only then queue locally**, in a SQLite queue with explicit state: `pending` / `sending`
   / `quarantined`, plus retry count, failure reason and exponential backoff. "What is stuck
   and why" is a question with an answer.
3. **Drain on every session start and every persist**, oldest first. A failure blocks the rest
   of *its own session* (inside a session, the order is the conversation) and nothing else.
4. **Clear the local store once everything is delivered**, `VACUUM` included, so no delivered
   conversation stays readable in a file outside AnhurDB.
5. **Never guess a session.** A chunk whose owning conversation cannot be proven is
   *quarantined*: kept whole, never sent, surfaced in every recall until a human decides.
   Writing it under any other id would merge two conversations.
6. **The flat file is the floor.** If SQLite cannot be opened at all, the write still lands on
   disk as a plain file. A safety net that shares a failure mode with the thing it protects is
   not a net.

There is no retry limit anywhere in this path. An outage delays memory; it never destroys it.

---

## SDK vs MCP

| | SDK (REST) | MCP |
|---|---|---|
| **For** | Application developers | AI IDE integrations |
| **Protocol** | HTTP REST | MCP over HTTP/SSE |
| **Auth** | `X-API-Key` header | API key in tool arguments |
| **Best for** | Production applications | Claude, Cursor, and similar tools |
| **Surface** | `Memory` client over REST | **23 tools** (ADR-0013 Fase 4, plus `delete_file`) |
| **Backend hop** | REST → smart-router → data plane | MCP server → data plane over **gRPC** |

Use the **SDK** for application code. Use **MCP** for IDE plugin integrations.

The **MCP tool surface** was cut from 47 tools to **22** on 2026-07-28 (ADR-0013
Fase 4), and is **23** today — `delete_file` was published 2026-08-08 under the ADR-0013 §3
admission rule (a verb with `destructiveHint` gets its own tool). Ground truth for the count
is `AnhurDB/mcp-server/internal/tools/surface22_test.go` (`const surfaceToolCount = 23`); the
file name is the contract-test name, not a running count. MCP *tool names* that no longer exist include `execute_ast`, `sdk_query`,
`semantic_walk`, `semantic_search`, `smart_search`, `get_record`, `read_content`,
`batch_read_content`, `search_shared`, `list_entities`, `get_entity_graph` and
`entity_timeline` — each was absorbed into one of the surviving tools (e.g. `execute_ast` →
`query(ast=)`, `smart_search` → `search(strategy=lexical)`, `read_content` →
`get_records(include=["content"])`). The canonical list and the complete 47→22
migration map live in `AnhurDB/docs/MCP_TOOLS.md`; the registration code is the final
authority (`AnhurDB/mcp-server/internal/tools/register22_*.go`). **An MCP tool that is
not in those files does not exist.**

This is an **MCP-only** change. The SDK method names in the tables above (`smart_search`,
`read_content`, `search_shared`, …) are unaffected — they are REST calls, and the public
REST API kept its shape.

---

## What Makes AnhurDB Different

- **14 record types** (11 cognitive + `file` + `router` + `document`) — beyond flat key-value storage
- **Entity knowledge graph** — named entities with typed relationships
- **Temporal versioning** — supersede old facts without losing history
- **Graph traversal** — walk and explore memory connections
- **Smart search** — relevance boosted by cognitive importance
- **File ingestion** — upload documents for async processing

---

## Links

- [ControlPlane](https://app.anhur.io/app) — Create API keys, manage projects
- [Docs](https://anhur.io) — Product docs and SDK guides
- [GitHub](https://github.com/Yoven/AnhurDB-SDK) — Source code, issues, contributions

### Score is not writable through `update`

`PATCH /api/v1/records/{id}` has no `score` field. It answers **200 and drops
the key** — so `update(id, score=8)` used to report success and change nothing.
Measured 2026-08-15; the same shape as an earlier defect with `archived`.

Use `set_score` / `SetScore` / `setScore`, which posts to
`POST /api/v1/records/set-score` — a replicated command that also invalidates
the read cache. `update` now **raises** if given `score` rather than dropping
it, because a silent no-op is worse than an error.

Note that `add`/`create` **can** pin a score at write time; only changing it
afterwards needs the dedicated route. And a corrected score reaches ranking on
the next maintenance pass, not instantly: it feeds the value term of the
cognitive weight, which selects the record's embedding fidelity band.
