/**
 * AnhurDB TypeScript SDK — the bi-temporal window of `POST /api/v1/search`
 * (`as_of` / `since` / `until`).
 *
 * One domain in one sentence: check the caller's temporal options and copy
 * them onto the search body under the server's keys. Kept out of
 * `searchRequest.ts` so the rule "as_of excludes since/until" has one home.
 *
 * Junior Tip [why the SDK refuses the combination itself, 2026-12-13, S7 F05]:
 * the server answers 400 for `as_of` together with `since`/`until`
 * (`database.TemporalFilter.Validate`). Refusing locally gives the SAME 400
 * shape without a round trip, and in the three SDKs at once. The instants are
 * NOT parsed here: the server owns RFC3339 parsing and its 400 names the bad
 * value, so a second, slightly different parser in the SDK could only drift.
 *
 * Junior Tip [not `acervoAsOf`]: `acervoAsOf` is a DAY for the L4 acervo leg
 * (wire key `acervo_as_of`). `asOf` is an INSTANT for the store legs (wire key
 * `as_of`). Different keys, different meanings; never merged.
 */

import { invalidArgumentError } from "./errors.js";
import type { SearchOptions, SearchPayload } from "./searchTypes.js";

/** The three temporal options, as the caller spelled them. */
type TemporalOptions = Pick<SearchOptions, "asOf" | "since" | "until">;

/**
 * Copy `asOf` / `since` / `until` onto `payload` as `as_of` / `since` /
 * `until`. Unset or `""` is omitted, so a caller who never uses them sends the
 * same body as before.
 *
 * @throws {AnhurQueryError} HTTP 400 (invalid_request) BEFORE any request when
 *   `asOf` is combined with `since`/`until`, or a value is not a string.
 */
export function applyTemporalFilter(payload: SearchPayload, options?: TemporalOptions): void {
  const asOf = temporalValue("asOf", options?.asOf);
  const since = temporalValue("since", options?.since);
  const until = temporalValue("until", options?.until);
  if (asOf !== "" && (since !== "" || until !== "")) {
    throw invalidArgumentError("INVALID_PARAM: 'asOf' cannot be combined with 'since' or 'until'");
  }
  if (asOf !== "") payload.as_of = asOf;
  if (since !== "") payload.since = since;
  if (until !== "") payload.until = until;
}

/**
 * One temporal option as wire text (`""` = not set).
 *
 * Junior Tip [why check the type at runtime]: the declared type is `string`,
 * but untyped JavaScript passes a `Date` here. `JSON.stringify` would turn it
 * into an ISO string and appear to work, while a number would be sent as a
 * number the server cannot read — refusing anything but a string keeps the
 * wire honest.
 */
function temporalValue(optionName: string, optionValue: unknown): string {
  if (optionValue === undefined || optionValue === null || optionValue === "") return "";
  if (typeof optionValue !== "string") {
    throw invalidArgumentError(`INVALID_PARAM: '${optionName}' must be an RFC3339 string`);
  }
  return optionValue;
}
