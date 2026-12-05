/**
 * AnhurDB TypeScript SDK — the acervo scope names and the local `specializations` check
 * (ADR-0048). A leaf module (imports only the error type) so `searchRequest.ts` and
 * `acervoApi.ts` can share it. Parity: Go `validateSpecializationsForScope`, Python
 * `validate_specializations`.
 *
 * @module
 */

import { AnhurError } from "./errors.js";

/** Reads ONLY the integrator acervo (L4). */
export const SEARCH_SCOPE_PUBLIC_LIBRARY = "public_library";
/** Reads L2 + L3 exactly as `shared_all` does, plus the L4. */
export const SEARCH_SCOPE_LIBRARY_ALL = "library_all";

/**
 * Return the list to put on the wire (`[]` = omit), or throw before any request.
 *
 * `specializations` outside `public_library` / `library_all` is refused locally, exactly as the
 * server refuses it (400): ignoring it would let a caller believe it had narrowed a search it
 * had not. A blank or non-string name is refused too.
 *
 * @throws {AnhurError} `INVALID_PARAM: ...` (invalid_request, not retryable).
 */
export function validateSpecializations(
  scope: string,
  specializations: readonly string[] | undefined,
): string[] {
  if (specializations === undefined || specializations.length === 0) return [];
  if (scope !== SEARCH_SCOPE_PUBLIC_LIBRARY && scope !== SEARCH_SCOPE_LIBRARY_ALL) {
    throw new AnhurError(
      `INVALID_PARAM: 'specializations' is only valid with scope '${SEARCH_SCOPE_PUBLIC_LIBRARY}' ` +
        `or '${SEARCH_SCOPE_LIBRARY_ALL}'`,
      undefined,
      "invalid_request",
    );
  }
  for (const name of specializations) {
    if (typeof name !== "string" || name.trim() === "") {
      throw new AnhurError(
        "INVALID_PARAM: 'specializations' must not contain an empty name",
        undefined,
        "invalid_request",
      );
    }
  }
  return [...specializations];
}
