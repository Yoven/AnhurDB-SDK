/**
 * AnhurDB TypeScript SDK — who this `Memory` writes as: its container tag and
 * its current session uuid.
 *
 * One domain in one sentence: derive the container tag (from `userId`, or from
 * a hash of the API key), mint session uuids from it, and remember which
 * session is current and whether the server has registered it. Split out of
 * `memory.ts` (1532 lines, house cut ~300) in 4.0.0; the derivation rules are
 * unchanged byte-for-byte.
 *
 * Junior Tip [one owner for mutable session state]: the session uuid is read
 * by search, written by `createSession`/`newSession`, and checked by every
 * write. When those lived as loose fields on a 1500-line class, any method
 * could reassign them. Keeping them in this one object, which only the session
 * and write domains mutate, is what makes "which session will this write land
 * in?" answerable by reading one file.
 */

import { createHash, randomBytes } from "node:crypto";

/**
 * `mem-` + the first 12 hex digits of SHA-256(apiKey), computed with
 * `node:crypto` — byte-for-byte the tag Go and Python derive:
 *
 *   Python: hashlib.sha256(api_key.encode("utf-8")).hexdigest()[:12]
 *   Go:     hex.EncodeToString(sha256.Sum256([]byte(apiKey)))[:12]
 *
 * Junior Tip [why `node:crypto` and no fallback, 2026-12-13, S7 F10]: this used
 * the global WebCrypto (`crypto.subtle`) and, when it was missing, fell back
 * SILENTLY to a DJB2 hash. On Node 18 the global `crypto` is not there without
 * a flag, so the same API key produced a different container tag in TS than in
 * Go/Python: one user's memories split across two containers with no error.
 * `node:crypto` `createHash` exists on every supported Node (18+), Deno, Bun and
 * edge runtimes with Node compatibility, and it is synchronous, so the tag is
 * known at construction. A runtime without `node:crypto` now fails to LOAD the
 * SDK — loudly — instead of writing under the wrong tag.
 */
function deriveTag(input: string): string {
  return createHash("sha256").update(input, "utf8").digest("hex").slice(0, 12);
}

/** Format a Date as `YYYYMMDD-HHMMSS` in UTC. */
function utcTimestamp(moment: Date = new Date()): string {
  const pad = (value: number) => String(value).padStart(2, "0");
  return (
    `${moment.getUTCFullYear()}${pad(moment.getUTCMonth() + 1)}${pad(moment.getUTCDate())}` +
    `-${pad(moment.getUTCHours())}${pad(moment.getUTCMinutes())}${pad(moment.getUTCSeconds())}`
  );
}

/**
 * Generate a 6-lowercase-hex random suffix (3 crypto-random bytes) for the
 * default auto-derived session UUID.
 *
 * The default session UUID is `<container_tag>-<YYYYMMDD-HHMMSS UTC>-<6 hex>`.
 * The UTC timestamp alone collides for two sessions opened in the same
 * wall-clock second, so a 3-byte crypto-random suffix disambiguates them. The
 * 6-hex width and the crypto source MUST match the other SDKs byte-for-byte:
 * Python `secrets.token_hex(3)`, Go `crypto/rand` 3 bytes -> hex, TS
 * `node:crypto` `randomBytes(3)` -> hex.
 */
function randomHexSuffix(): string {
  // node:crypto, not the global WebCrypto: the global is absent on Node 18
  // without a flag, which made minting a session throw (S7 F10, 2026-12-13).
  return randomBytes(3).toString("hex");
}

/** A fresh local session uuid for `containerTag` (not yet registered). */
export function mintSessionUuid(containerTag: string): string {
  return `${containerTag}-${utcTimestamp()}-${randomHexSuffix()}`;
}

/**
 * The container tag and current session of one `Memory` instance.
 *
 * The tag is `userId` when given, otherwise `mem-` + the first 12 hex of
 * SHA-256(apiKey). Both are known synchronously at construction (since
 * 2026-12-13); `ready` is kept, already resolved, so every `await ready` in the
 * SDK and in caller code keeps working.
 */
export class MemoryIdentity {
  private tag: string;
  /** Current session uuid (minted locally at construction; not yet registered). */
  sessionUuid: string;
  /** True only after a successful createSession/openSession (server ledger). */
  sessionRegistered = false;
  /** Resolves once the container tag (and default session) exist. */
  readonly ready: Promise<void>;

  constructor(apiKey: string, userId?: string) {
    this.tag = userId ? userId : `mem-${deriveTag(apiKey)}`;
    this.sessionUuid = mintSessionUuid(this.tag);
    this.ready = Promise.resolve();
  }

  /** The container tag every memory of this user/agent is grouped under. */
  get containerTag(): string {
    return this.tag;
  }
}
