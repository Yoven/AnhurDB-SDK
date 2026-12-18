# AnhurDB memory for Hermes

> **Superado em 2026-10-17 — não é o plugin do Hermes Agent.** Este diretório é um plugin do
> **Claude Code** apontado para outro container, e o Hermes Agent não consegue carregá-lo. Ele
> saiu do marketplace `anhur`. Para o Hermes, use o provider Python em
> [`../hermes-agent/`](../hermes-agent/README.md). Ver `../docs/PLUGIN_PLATFORMS.md`, seção 3.

Give a second, isolated agent identity — **Hermes** — a **persistent, sovereign long-term memory**
backed by [AnhurDB](https://anhur.io).

This plugin is the **same engine** as the default [`anhurdb-memory`](../claude) plugin (they share
`github.com/anhurdb/anhur-memory-core` so they never drift). The only difference is **identity**: the
Hermes plugin reads/writes under its OWN tenant (via `ANHUR_API_KEY`), its own container
(`hermes-ltm`), and its own on-disk state dir (`~/.anhur-hermes-memory`). Install both side-by-side to
keep two separate memories that never mix.

- **Auto-recall** — at the start of every session, the Hermes AnhurDB profile (decisions, facts,
  preferences, recent topics) is injected into context. It wakes up remembering.
- **Auto-persist** — after every turn (and at session end) the new conversation is saved to AnhurDB
  (one memory per turn). AnhurDB's **Smart Units** then distill it into typed memories —
  `fact` / `preference` / `decision` / `risk` / `task` / `emotion` — whenever Smart Units are enabled
  on your AnhurDB (see [Structured memory](#structured-memory-smart-units) below).
- **No silent loss at the boundary** — if AnhurDB is unreachable when a turn ends, the turn is
  queued to disk and retried on the next persist or session start, whichever comes first. A crash risks at most the in-flight turn.
- **The key never touches the transcript** — it lives only in `ANHUR_API_KEY` (env), sent as the
  `X-API-Key` header. This honors AnhurDB's auth model: a master key for services, **one API key
  per tenant** — nothing else.

The engine is a **single static Go binary that dogfoods the official AnhurDB Go SDK**
(`github.com/Yoven/AnhurDB-SDK/v2/golang/v4`) — so it inherits the SDK's HTTP transport and error handling,
and has **zero runtime dependencies** (no python, no jq, no curl). The plugin also registers the
AnhurDB **MCP tools** for explicit recall/store during a session.

> **MCP key (since 0.2.19).** The MCP endpoint refuses a connection without a key (HTTP 401), and it
> binds the session to that key's tenant. `.mcp.json` therefore gets the key from a `headersHelper`
> (`scripts/mcp-headers.sh`) that reads **`~/.anhur-hermes-memory/env`**, the same file the hooks use.
> It deliberately ignores `ANHUR_API_KEY` in the Claude Code process environment: that is where the
> default `anhurdb-memory` plugin's opt-in puts the *other* identity's key, and a static
> `"${ANHUR_API_KEY}"` header would make the Hermes tools read and write that other tenant. With no
> usable key in the Hermes file the helper sends none, so the MCP server shows as failed (401).

## What's in here

```
plugins/hermes/
├── .claude-plugin/plugin.json    # plugin manifest (name: anhurdb-memory-hermes)
├── .mcp.json                     # registers the AnhurDB MCP server (https://db.anhur.io/mcp, key via headersHelper)
├── hooks/hooks.json              # SessionStart→recall, Stop+SessionEnd→persist
├── scripts/mcp-headers.sh        # MCP headersHelper: X-API-Key from ~/.anhur-hermes-memory/env
├── cmd/anhur-hermes-memory/      # thin main → core.Run with the Hermes identity
│   └── main.go
├── go.mod / Makefile             # build → bin/anhur-hermes-memory-<os>-<arch> (static)
├── bin/anhur-hermes-memory       # committed wrapper: execs the prebuilt binary for your OS/arch
├── bin/anhur-hermes-memory-*     # prebuilt per-platform binaries (committed; no toolchain needed)
└── .env.example                  # configuration template

plugins/core/                     # the SHARED engine (imported by claude + hermes)
```

## Prerequisites

- An AnhurDB endpoint at `ANHUR_URL` — `https://db.anhur.io`.
- **No Go toolchain** for a marketplace install — prebuilt binaries ship for macOS and Linux
  (arm64/amd64). Go 1.24+ is only needed to build from source.
- A **per-tenant** AnhurDB API key for the Hermes tenant (not the master key) — the same key the MCP
  tools accept.
- For **structured memory** (decisions/facts/emotions — not just raw turns), your AnhurDB must have
  **Smart Units** enabled (its cognitive layer; on by default on the hosted plans). Without them,
  every turn is still saved, but nothing is distilled from it. See
  [Structured memory](#structured-memory-smart-units).

## Install

1. **Build from source** (optional — the plugin ships prebuilt binaries):
   ```bash
   cd v2/plugins/hermes && make build   # → bin/anhur-hermes-memory-<os>-<arch> (static)
   ```

2. **Configure** the environment (see `.env.example`). At minimum:
   ```bash
   export ANHUR_API_KEY="anhur_…your_hermes_tenant_key…"
   export ANHUR_URL="https://db.anhur.io"
   export ANHUR_CONTAINER="hermes-ltm"
   ```
   Put these where they reach the Claude Code process (shell profile, or a gitignored file you
   `source`). **Never commit the key.** The hooks `source $HOME/.anhur-hermes-memory/env` before
   running the binary, so that 0600 file (outside the repo) is the canonical place for these vars.

   > **`ANHUR_CONTAINER` is your memory profile — choose it once and keep it stable.** The API key
   > selects your *tenant*; `ANHUR_CONTAINER` names the memory profile **within** it that recall
   > reads from. If you change it later, recall stops surfacing what was saved under the old name —
   > nothing is lost (it's still there under the old name), it just isn't re-surfaced. So pick a
   > stable value now.

3. **Install the plugin.** The hermes plugin is no longer in the `anhur` marketplace (its
   manifest lists only `anhurdb-memory`), so `/plugin install anhurdb-memory-hermes@anhur` does not
   work. For Hermes Agent use `../hermes-agent` (see its INSTALL.md). To wire this engine by hand,
   `make install` puts it on a stable path and you wire the five hooks yourself — see
   ../claude/README.md -> Option B.

4. **Start a new session.** On startup the Hermes AnhurDB memory is injected; after each turn it
   persists.

## Verify it works (without waiting for a session)

```bash
export ANHUR_API_KEY="…" ANHUR_URL="https://db.anhur.io" ANHUR_CONTAINER="hermes-ltm"

# Recall: prints your <anhur-memory> block.
./bin/anhur-hermes-memory recall </dev/null

# Persist: feed it a fake Stop payload pointing at a JSONL transcript.
echo '{"session_id":"test","transcript_path":"/path/to/a.jsonl"}' | ./bin/anhur-hermes-memory persist
```

Diagnostics (never the key) go to `$ANHUR_STATE_DIR/plugin.log` (default `~/.anhur-hermes-memory/plugin.log`).

## How the memory loop works

```
SessionStart ─▶ recall  ─▶ flush any turns queued from a previous offline moment
                        └▶ read your profile, inject the <anhur-memory> block
   …turns…
Stop (each)  ─▶ persist ─▶ save the new turn  (on failure: queue to disk; every later persist retries)
SessionEnd   ─▶ persist ─▶ final flush of any remaining turns
```

Each saved turn becomes a memory in AnhurDB. From there AnhurDB's **Smart Units** distill it into
typed memories, keep them current, and retire contradicted facts so recall stays accurate over time —
see [Structured memory](#structured-memory-smart-units).

## Structured memory (Smart Units)

Saving your turns is only half of it. Turning them into typed memories you can recall — `fact`,
`preference`, `decision`, `risk`, `task`, `emotion` — is done by AnhurDB's **Smart Units (SUs)**, its
cognitive layer. The plugin saves every turn no matter what; the Smart Units distill it.

**This is the most common "why is my memory empty?" surprise.** If Smart Units aren't enabled on your
AnhurDB, your turns are still saved safely, but recall stays thin — you'll see few or no
Decisions/Facts in the `<anhur-memory>` block, because nothing has been distilled yet.

- Enable Smart Units on your AnhurDB (hosted plans have them on by default).
- Distillation is **asynchronous** — a saved turn becomes typed memories a short while later, not
  instantly. Recall right after saving may not show them yet; check again shortly.
- **Nothing is lost while you wait** — your raw turns are durable in AnhurDB, and the Smart Units
  catch up.

## Relationship to the `anhurdb-memory` (Claude) plugin

Both plugins are the exact same engine (`plugins/core`). The seam between them is a three-field
`core.Config` in each plugin's `cmd/.../main.go`:

| Field              | claude                    | hermes                    |
| ------------------ | ------------------------- | ------------------------- |
| `StateDirName`     | `.anhur-claude-memory`    | `.anhur-hermes-memory`    |
| `DefaultContainer` | `claude-ltm`              | `hermes-ltm`              |
| `BinaryName`       | `anhur-claude-memory`     | `anhur-hermes-memory`     |

Everything else — the recall/persist loop, the no-silent-loss disk queue, tool-block handling, chunk
splitting — is shared, so a fix to either plugin's behaviour is made once in `plugins/core`.

## Building / distributing

`make build` uses `CGO_ENABLED=0` for a fully static binary. For a standalone build outside this
monorepo, drop the `replace` directives in `go.mod` and `go get` the core + SDK modules, then
`make build`.

## Security

The API key is read from `ANHUR_API_KEY` and sent only as the `X-API-Key` header by the SDK. It is
never echoed to stdout/stderr, written to the plugin log, or placed in the transcript. Use a
per-tenant key scoped to exactly the memory this agent should see.
