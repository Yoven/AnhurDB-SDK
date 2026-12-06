# AnhurDB memory provider for the Hermes Agent

Sovereign long-term memory for [Hermes Agent](https://github.com/NousResearch/hermes-agent),
backed by AnhurDB. It is a **memory provider plugin** (`MemoryProvider`), not a
Claude Code plugin — the Hermes Agent has its own plugin format and would never
load the hook-based layout that lives in `../hermes/`.

What it does, per session:

| Host call | What this plugin does |
|---|---|
| `is_available()` | Answers honestly, and says **out loud** why not (no key, no SDK, no config). |
| `initialize(session_id)` | Registers **that** session id in AnhurDB, drains the disk queue, fetches the profile. |
| `system_prompt_block()` | Injects `<anhur-memory>`: decisions, facts, preferences, recent topics. |
| `prefetch(query)` | Bounded hybrid recall for the upcoming turn, as `<anhur-recall>`. |
| `sync_turn(user, assistant)` | Persists the turn under its session. On failure it goes to a **durable disk queue** and is retried on the next turn. |
| `get_tool_schemas()` | `anhurdb_recall` and `anhurdb_search` for explicit lookups. |
| `backup_paths()` | Declares the state dir so `hermes backup` captures un-persisted turns. |

**The inviolable rule: 1 Hermes session = 1 AnhurDB session.** The Hermes
session id is used verbatim as the AnhurDB session id. A turn whose session
cannot be proven is *quarantined*, never attributed to a neighbouring
conversation.

---

## Install

### 1. Install the AnhurDB Python SDK into the Hermes environment

The plugin dogfoods the official SDK (`anhurdb`), and Hermes runs from its own
Python environment, so the SDK must be importable **there**. Do not guess the
path: Hermes has moved its environment between versions. Ask the running Hermes
which interpreter it uses, then install into that one:

```bash
HERMES_PYTHON="$(tr '\0' ' ' < /proc/$(pgrep -f 'hermes_cli.main' | head -n 1)/cmdline | cut -d' ' -f1)"
uv pip install --python "$HERMES_PYTHON" \
  https://github.com/Yoven/AnhurDB-SDK/releases/download/v2/python/v4.2.0/anhurdb-4.2.0-py3-none-any.whl
```

With no Hermes running, the plugin itself tells you: its log prints the exact
`uv pip install --python <interpreter> …` line the first time the SDK is missing.
A Hermes update can rebuild that environment and drop the SDK; the same log line
comes back when it does.

**Installed from a checkout? You can skip this step.** When the plugin directory is this
repository (or a symlink into it), the SDK source sits two directories away
(`v2/python`), and the plugin uses it whenever the environment has no `anhurdb`. An SDK
installed in the environment always wins. This is what keeps memory working after a
Hermes update rebuilds its environment.

The SDK is not on PyPI, so `pip install anhurdb` does not work; use the release
wheel above. Working on the SDK itself? Install your checkout instead:
`pip install -e /path/to/AnhurDB-SDK/v2/python`.

If you skip this, the plugin still loads and reports the exact command above
through `is_available()` — it never fails silently.

### 2. Install the plugin

```bash
# From a git repository (clones into ~/.hermes/plugins/<manifest name>):
hermes plugins install <git-url-of-this-plugin>

# Or, from this checkout — copy or symlink it:
cp -r /path/to/AnhurDB-SDK/v2/plugins/hermes-agent ~/.hermes/plugins/anhurdb
```

> **The directory name IS the provider id.** Hermes keys memory providers by
> the directory under `~/.hermes/plugins/` (`plugins/memory/__init__.py`
> → `_iter_provider_dirs` uses `child.name`), and `memory.provider` in
> `~/.hermes/config.yaml` must match it. Install it as **`anhurdb`** — not as
> `hermes-agent`, which is only the folder name inside this SDK repo.
>
> User-installed memory providers live in `~/.hermes/plugins/<name>/`, flat.
> The `plugins/memory/<name>/` layout is for providers **bundled** inside the
> hermes-agent repo.

### 3. Configure the key

Either through the wizard:

```bash
hermes memory setup      # pick "anhurdb"; the key is written to ~/.hermes/.env (0600)
```

…or by writing the plugin's own file (see `.env.example`):

```bash
mkdir -p ~/.anhur-hermes-memory && chmod 700 ~/.anhur-hermes-memory
cp .env.example ~/.anhur-hermes-memory/env && chmod 600 ~/.anhur-hermes-memory/env
$EDITOR ~/.anhur-hermes-memory/env
```

Both paths work, and **the process environment always wins** over the file.
Use a **per-tenant** key, never the master key.

### 4. Activate

`hermes memory setup` writes it for you; manually it is:

```yaml
# ~/.hermes/config.yaml
memory:
  provider: anhurdb
```

Start a new session. Confirm with `hermes memory status`.

---

## Verify it actually works

A plugin that *looks* installed and stores nothing is this project's number-one
failure mode. Check, in order:

```bash
hermes memory status                     # provider: anhurdb
tail -f ~/.anhur-hermes-memory/plugin.log  # config + per-session lines
HERMES_PLUGINS_DEBUG=1 hermes chat       # verbose plugin discovery on stderr
ls ~/.anhur-hermes-memory/queue           # EMPTY = everything reached AnhurDB
```

The plugin log records the key's **source** (`environment` / `file` /
`missing`) on every session — never the key itself. That single line is what
would have made the 12.8-day blackout of the sibling Claude Code plugin
diagnosable on day one.

A non-empty `queue/` is not data loss: those turns are retried on every
subsequent turn, and the model is told about them in its context block so it
can tell you. A non-empty `queue/quarantine/` **is** something only you can
fix: those turns have no provable session, so they are never written anywhere.

---

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `ANHUR_API_KEY` | — | **Required.** Tenant API key. Never logged. |
| `ANHUR_URL` | SDK `DEFAULT_CLOUD_URL` | AnhurDB endpoint. |
| `ANHUR_CONTAINER` | `hermes-ltm` | Memory profile within the tenant. Keep it stable. |
| `ANHUR_STATE_DIR` | `~/.anhur-hermes-memory` | Queue, quarantine, plugin log. |
| `ANHUR_ENV_FILE` | `<state dir>/env` | Alternative config file location. |
| `ANHUR_HTTP_TIMEOUT` | `15` | Seconds per write call (background). |
| `ANHUR_PREFETCH_TIMEOUT` | `5` | Seconds per recall call (inline in the turn). |
| `ANHUR_RECALL_LIMIT` | `8` | Items per profile section / recall hits. |
| `ANHUR_MAX_CHUNK_CHARS` | `24000` | Size of each persisted chunk. |

---

## Design notes (and what breaks if you "simplify" them)

**The safety net never depends on what it protects.** The disk queue needs no
API key, no network, and no SDK. A turn is queued even when the plugin is
completely unconfigured — because the 2026-07-30 post-mortem found the previous
safety net sitting *behind* the same early-return that disabled writing, so it
died together with the thing it was supposed to save.

**Nothing third-party is imported at module level.** Hermes' memory loader
executes every `*.py` in the plugin directory and, if one raises, logs it at
`debug` and moves on — the plugin then simply "does not appear". An
`import anhurdb` at the top of a module would turn *"SDK not installed"* into
*"plugin vanished"*. The SDK is imported inside functions so its absence
becomes a sentence in `is_available()` instead.

**Writes are pinned to an explicit session id.** The SDK's `create_session`
mutates the client's own registered session as a side effect, and one runtime
serves turns from different sessions (gateway group chats). Every write passes
`session_id=` explicitly, so no turn can inherit its neighbour's session.

**`on_session_switch` is not optional.** Hermes rotates `session_id` on
`/resume`, `/branch`, `/reset`, `/new`, and on context compression, *without*
recreating the provider. A provider that caches the session only in
`initialize` keeps writing the new conversation into the old session — two
conversations merged into one record. That hook is the defence.

**Drain before write.** Queued turns are replayed *before* the current turn is
sent, so recovered memories keep their original order.

**Local state is a last resort, not a first reflex.** A write is attempted up to
**3 times** before anything touches disk, so a leader election or a reconnect
never leaves a second copy of the user's memory locally. A definitive refusal
(401, 409, 422) is *not* retried — the server answered, and repeating only
spends the user's turn to hear the same thing. The turn is queued in both cases;
what changes is *when* the disk gets involved. See `delivery_retry.py`.

**The queue has explicit state.** `queue.db` (stdlib `sqlite3`, no new
dependency) holds `pending` / `sending` / `quarantined` per item, with
`retry_count`, `last_error` and a doubling backoff capped at 30 minutes. The
previous scheme encoded everything in the *file name*, so a turn failing for ten
days was indistinguishable from one queued a second ago. There is **no retry
limit**: "tried too many times" must never become "threw it away".

**A failure blocks only its own session.** Inside a conversation the order *is*
the conversation, so turn 7 never overtakes a stuck turn 5. Across conversations
nothing is blocked — global head-of-line blocking let one session at its record
cap freeze every other conversation. Cost against a dead backend is one attempt
per *session*, not per item.

**Once everything is delivered, the local store is cleared** — `VACUUM`
included, because `DELETE` only marks pages free and delivered conversation text
stays readable in the file otherwise. Quarantined turns hold that cleanup: they
are the only data that exists *nowhere else*.

**The flat file is still the floor.** If `sqlite3` cannot open the database at
all, `StateQueue` falls back to the original `DurableTurnQueue` envelopes. The
`StateQueue` carries the floor inside it and is constructed *always*, never on
demand — a recovery path that is only built at the moment of failure is a
recovery path nobody has ever exercised.

**The Claude Code plugin implements the identical rule in Go**, and
[`../tests/parity`](../tests/parity) compares both arms on shared scenarios and
fails if they drift. It is what caught the empty-`ANHUR_API_KEY` masking bug on
the Go side on 2026-07-31.

**Deliberate divergence from the Claude Code plugin:** only the rendered
dialogue (`USER:` / `ASSISTANT:`) is persisted. The raw `messages` list with
tool calls and tool results is available and intentionally **not** stored —
the AnhurDB extraction pipeline is calibrated on clean dialogue. The sibling
plugin's `ANHUR_INCLUDE_TOOLS=calls` behaviour has no equivalent here yet.

---

## File references and document attachments

What is recorded. When a turn edits files with `write_file` or `patch`, the plugin
fingerprints each file (sha256) right after the turn and stores
`metadata.file_refs = [{root, path, sha256, upload_record_id?}]` on the episodic
record(s) that turn created. `root` is the nearest folder holding `.git`, or the
file's own folder. At most 50 refs per turn; files over 32 MiB are not hashed.

What is uploaded. Each edited **document** (`.md .markdown .txt .rst .adoc .pdf .docx`)
is uploaded as an attachment of the turn's first episodic record, at most 5 per turn,
128 KiB each, within a 10 s budget. The id of the attachment is stored as
`upload_record_id` on that file's ref. Code is never uploaded. A document is also
skipped when any part of its path starts with `.`, when its name contains `secret`,
`credential`, `password`, `passwd`, `token`, `apikey`, `api_key`, `api-key`, `private`
or `id_rsa`, when it is not inside the session's working directory, or when it changed
between the fingerprint and the upload.

What recall does. In `prefetch`, a recalled memory whose source turn edited a file that
now differs on disk (or is gone) gets ` ⚠ edited when this was written, differs on disk
now: <paths>` after its similarity text, and the block gains one explanatory line. A
block with no such memory is unchanged. If the lookup is slow or fails, the block comes
out without warnings and one log line says why.

The trust rule, in two sentences. Stored refs come from the tenant, so they are never
trusted: the disk is touched only for a root that is the working directory, something
below it, or a repository that contains it, and never for `/`, the home directory or any
folder above it. A ref that cannot be proven safe is "unverifiable" and stays silent.
A stored path is inspected one component at a time and never followed through a symlink: a
file reached through one is unverifiable, with the same answer whether the link's target
exists or not. The file is hashed through the descriptor that was inspected, so a path
swapped for a symlink in between is refused, not followed.

The Claude Code plugin (`plugins/core`) writes and checks the same format with the same
limits, so a memory written by either plugin is checked by the other.

Limits:

- Only edits made through `write_file` and `patch` are seen. A `patch` in V4A mode
  (no `path`), shell commands and other tools are not.
- A new version of a document does not replace the old attachment. The old one stays,
  and the ⚠ warning is what tells you the file moved on.
- Nothing is recorded or uploaded for a turn that was queued on disk, or when the turn
  is replayed later: the file on disk is no longer that turn's file.
- Relative tool paths are resolved against the process working directory. That is right
  for a local backend and wrong for a remote one.

---

## Tests

```bash
cd v2/plugins/hermes-agent
python -m pytest tests/ -q
```

The suite loads the plugin exactly the way Hermes does (synthetic package,
per-file `spec_from_file_location`) and runs the provider end-to-end against a
fake AnhurDB HTTP server through the **real** `anhurdb` SDK — so an SDK
transport regression (like the 2026-07-30 truncated-response bug that made
search return `[]` with no error) fails here rather than in someone's memory.

`tests/test_host_contract.py` goes further: when a real Hermes Agent install is
present (`~/.hermes/hermes-agent`, or `HERMES_AGENT_DIR`), it runs the plugin
inside **that** runtime — its discovery heuristic, its `MemoryProvider` ABC,
its `MemoryManager` fan-out — and asserts a turn lands under the right session.
It skips cleanly when no install is found, and never touches the operator's
real Hermes home or AnhurDB state directory.
