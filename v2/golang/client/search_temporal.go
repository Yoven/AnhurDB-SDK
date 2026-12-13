package client

// search_temporal.go — one domain (F05, 2026-12-13): the bi-temporal filters
// of POST /api/v1/search (as_of / since / until, RFC3339 strings) — the local
// exclusivity rule and the payload keys.
//
// Junior Tip [why this file exists at all]: WithAsOf / WithSince / WithUntil are
// ReadOptions, so they always COMPILED on Search. Until 4.2.0 runSearch never
// put them on the wire, and the server (which reads all three on /search,
// model.SearchRequest) answered 200 with an unfiltered result the caller read as
// "filtered". An option the SDK accepts must be sent or refused, never dropped.

// validateSearchTemporalWindow refuses as_of combined with since/until before
// the request leaves. as_of is a snapshot instant and since/until a range; the
// server rejects the mix with HTTP 400, so the SDK knows the answer already.
// Format validation (RFC3339) stays with the server, whose 400 names the field.
func validateSearchTemporalWindow(cfg *searchConfig) error {
	if cfg.asOf != "" && (cfg.since != "" || cfg.until != "") {
		return newValidationError("INVALID_PARAM: Search: as_of cannot be combined with since or until")
	}
	return nil
}

// applySearchTemporalFilters writes the keys the caller set, omitting the rest
// (the same omit-unless-set discipline as every other search knob).
func applySearchTemporalFilters(payload map[string]interface{}, cfg *searchConfig) {
	if cfg.asOf != "" {
		payload["as_of"] = cfg.asOf
	}
	if cfg.since != "" {
		payload["since"] = cfg.since
	}
	if cfg.until != "" {
		payload["until"] = cfg.until
	}
}
