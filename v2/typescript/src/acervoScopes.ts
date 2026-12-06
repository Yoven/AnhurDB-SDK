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

/**
 * Return the `acervo_as_of` day to put on the wire (`""` = omit), or throw before any request.
 *
 * Mirrors the server's `ParseAcervoAsOf` (ADR-0049 §9): strict `YYYY-MM-DD` (no trimming, no
 * timestamps, no one-digit months), year 1900..2099, only with the two acervo scopes. It is NOT
 * the store legs' `as_of` (an RFC3339 instant): different key, different meaning, never merged.
 *
 * @throws {AnhurError} `INVALID_PARAM: ...` (invalid_request, not retryable).
 */
export function validateAcervoAsOf(scope: string, acervoAsOf: string | undefined): string {
  if (acervoAsOf === undefined || acervoAsOf === "") return "";
  if (scope !== SEARCH_SCOPE_PUBLIC_LIBRARY && scope !== SEARCH_SCOPE_LIBRARY_ALL) {
    throw new AnhurError(
      `INVALID_PARAM: 'acervoAsOf' is only valid with scope '${SEARCH_SCOPE_PUBLIC_LIBRARY}' ` +
        `or '${SEARCH_SCOPE_LIBRARY_ALL}'`,
      undefined,
      "invalid_request",
    );
  }
  const malformed = new AnhurError(
    "INVALID_PARAM: 'acervoAsOf' must be a day in the form YYYY-MM-DD",
    undefined,
    "invalid_request",
  );
  if (typeof acervoAsOf !== "string" || !/^[0-9]{4}-[0-9]{2}-[0-9]{2}$/.test(acervoAsOf)) throw malformed;
  const year = Number(acervoAsOf.slice(0, 4));
  const month = Number(acervoAsOf.slice(5, 7));
  const day = Number(acervoAsOf.slice(8, 10));
  // Date.UTC rolls 2026-02-30 into March; the round trip catches it.
  const parsed = new Date(Date.UTC(year, month - 1, day));
  if (
    parsed.getUTCFullYear() !== year || parsed.getUTCMonth() !== month - 1 || parsed.getUTCDate() !== day
  ) {
    throw malformed;
  }
  if (year < 1900 || year > 2099) {
    throw new AnhurError(
      "INVALID_PARAM: 'acervoAsOf' year must be between 1900 and 2099",
      undefined,
      "invalid_request",
    );
  }
  return acervoAsOf;
}
