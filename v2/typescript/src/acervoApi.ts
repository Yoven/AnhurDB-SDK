/**
 * AnhurDB TypeScript SDK — the L4 acervo surface of `Memory` (ADR-0048): the two scope
 * shortcuts and the subscription read. Same file boundary as `search.ts`: a base class in the
 * `Memory` chain, so the methods sit on the instance exactly like every other.
 *
 * Junior Tip [the SDK never picks these scopes for you]: `searchShared` (`scope=shared_all`) is
 * unchanged and never reads the acervo. A consumer that wants it asks by name —
 * `searchPublicLibrary` / `searchLibraryAll` — so an existing integration cannot start paying
 * for (or leaking into) a plane it never asked for.
 *
 * @module
 */

import type { AcervoPage, AcervoPageVariant, AcervoSubscription } from "./acervoTypes.js";
import { AnhurError } from "./errors.js";
import { SEARCH_SCOPE_LIBRARY_ALL, SEARCH_SCOPE_PUBLIC_LIBRARY } from "./acervoScopes.js";
import { MemorySearchApi } from "./search.js";
import type { SearchResult } from "./searchResults.js";
import type { SearchOptions } from "./searchTypes.js";

/** The acervo half of `Memory`; abstract, owns no state (see {@link MemorySearchApi}). */
export abstract class MemoryAcervoApi extends MemorySearchApi {
  /**
   * Search ONLY the integrator acervo (`scope=public_library`). `sessions` is mandatory — see
   * {@link MemorySearchApi.search}. Pass `{ specializations: [...] }` to name the partitions and
   * `{ acervoAsOf: "YYYY-MM-DD" }` for the day the rule was in force (ADR-0049 §9);
   * a caller-supplied `scope` is overridden (the method name is the promise).
   */
  async searchPublicLibrary(
    query: string,
    sessions: string[],
    options?: SearchOptions): Promise<SearchResult[]> {
    return this.search(query, sessions, { ...options, scope: SEARCH_SCOPE_PUBLIC_LIBRARY });
  }

  /**
   * Search tenant_shared + client_shared + the acervo (`scope=library_all`). `sessions` is
   * mandatory — see {@link MemorySearchApi.search}.
   */
  async searchLibraryAll(
    query: string,
    sessions: string[],
    options?: SearchOptions): Promise<SearchResult[]> {
    return this.search(query, sessions, { ...options, scope: SEARCH_SCOPE_LIBRARY_ALL });
  }

  /**
   * Read the authenticated tenant's OWN acervo subscription
   * (`GET /api/v1/acervo/subscription`) so an integrator can validate its especializacao names
   * before searching. Read-only: a read_only or l1_only key may call it. A tenant with no
   * subscription gets `integrator === ""` and empty lists.
   */
  async getAcervoSubscription(): Promise<AcervoSubscription> {
    await this.searchTagReady;
    const data = await this.searchTransport.get<Partial<AcervoSubscription> | null>(
      "/api/v1/acervo/subscription");
    return {
      integrator: data?.integrator ?? "",
      home: data?.home ?? [],
      consultable: data?.consultable ?? [],
    };
  }

  /**
   * Open ONE page of an acervo hit
   * (`GET /api/v1/acervo/pages/{doc_key}/{page_number}?variant=...`).
   *
   * `docKey` / `pageNumber` come from `hit.provenance_detail` (`doc_key`, `page_start`,
   * `page_prev`, `page_next`). `variant` is `"webp"` (default), `"thumb"` (both `image/webp`) or
   * `"text"` (`text/plain`).
   *
   * Junior Tip [404 means "not for you OR not there"]: the server answers an unsubscribed
   * tenant, a bad parameter and a missing page with the SAME 404 (no existence oracle), so the
   * `not_found` error is never worth retrying.
   *
   * @throws {AnhurError} `INVALID_PARAM` (invalid_request) for an empty `docKey`,
   *   `pageNumber < 1` or an unknown `variant` — no request is sent.
   */
  async getAcervoPage(
    docKey: string,
    pageNumber: number,
    variant: AcervoPageVariant = "webp"): Promise<AcervoPage> {
    if (typeof docKey !== "string" || docKey.trim() === "") {
      throw new AnhurError("INVALID_PARAM: 'docKey' must not be empty", undefined, "invalid_request");
    }
    if (!Number.isInteger(pageNumber) || pageNumber < 1) {
      throw new AnhurError(
        `INVALID_PARAM: 'pageNumber' must be an integer >= 1 (pages are 1-based), got ${String(pageNumber)}`,
        undefined,
        "invalid_request");
    }
    if (variant !== "webp" && variant !== "thumb" && variant !== "text") {
      throw new AnhurError(
        `INVALID_PARAM: 'variant' must be "webp", "thumb" or "text", got ${JSON.stringify(variant)}`,
        undefined,
        "invalid_request");
    }
    await this.searchTagReady;
    // encodeURIComponent: a "/" inside a URL docKey must stay in ONE path segment (%2F).
    return this.searchTransport.getBytes(
      `/api/v1/acervo/pages/${encodeURIComponent(docKey)}/${pageNumber}`,
      { variant });
  }
}
