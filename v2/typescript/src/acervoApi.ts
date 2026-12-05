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

import type { AcervoSubscription } from "./acervoTypes.js";
import { SEARCH_SCOPE_LIBRARY_ALL, SEARCH_SCOPE_PUBLIC_LIBRARY } from "./acervoScopes.js";
import { MemorySearchApi } from "./search.js";
import type { SearchResult } from "./searchResults.js";
import type { SearchOptions } from "./searchTypes.js";

/** The acervo half of `Memory`; abstract, owns no state (see {@link MemorySearchApi}). */
export abstract class MemoryAcervoApi extends MemorySearchApi {
  /**
   * Search ONLY the integrator acervo (`scope=public_library`). `sessions` is mandatory — see
   * {@link MemorySearchApi.search}. Pass `{ specializations: [...] }` to name the partitions;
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
}
