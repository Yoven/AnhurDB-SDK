package client

// acervo_as_of.go — the `acervo_as_of` search option (ADR-0049 §9, amendment 2026-12-06 f).
//
// One domain in one sentence: "the reference DAY of the L4 leg, and the local check that
// mirrors the server's rule so a bad day never leaves the process".
//
// Junior Tip [two different 'as of' on one request]: WithAsOf is an RFC3339 INSTANT that
// rewinds the visibility of records in the L1/L2/L3 stores. WithAcervoAsOf is a calendar DAY
// ("YYYY-MM-DD", UTC) that says which acervo rule was in force; it reaches ONLY the L4 leg.
// They are different wire keys (`as_of` vs `acervo_as_of`), can be sent together and must
// never be merged: merging would change what the stores return.

import (
	"time"
)

const (
	// acervoAsOfLayout is the only accepted shape: a zero-padded calendar day.
	acervoAsOfLayout = "2006-01-02"
	// acervoAsOfMinYear and acervoAsOfMaxYear are the server's bounds (inclusive).
	acervoAsOfMinYear = 1900
	acervoAsOfMaxYear = 2099
)

// WithAcervoAsOf sets the reference day of the L4 acervo leg: which rule was in force on
// that day ("YYYY-MM-DD", UTC). Valid ONLY with scope public_library or library_all; any
// other scope, or a malformed day, is refused locally (INVALID_PARAM) exactly as the server
// refuses it (400). An empty string means "today" and is omitted from the request.
//
// It is NOT WithAsOf: that one is an RFC3339 instant for the store legs.
func WithAcervoAsOf(day string) SearchOption {
	return func(cfg *searchConfig) {
		cfg.acervoAsOf = day
	}
}

// validateAcervoAsOfForScope mirrors the server's ParseAcervoAsOf: strict YYYY-MM-DD (no
// trimming, no timestamps, no one-digit months), year 1900..2099, acervo scopes only.
func validateAcervoAsOfForScope(scope string, day string) error {
	if day == "" {
		return nil
	}
	if scope != SearchScopePublicLibrary && scope != SearchScopeLibraryAll {
		return newValidationError(
			"INVALID_PARAM: 'acervo_as_of' is only valid with scope %q or %q",
			SearchScopePublicLibrary, SearchScopeLibraryAll)
	}
	if len(day) != len(acervoAsOfLayout) {
		return newValidationError("INVALID_PARAM: 'acervo_as_of' must be a day in the form YYYY-MM-DD")
	}
	parsedDay, parseError := time.Parse(acervoAsOfLayout, day)
	if parseError != nil || parsedDay.Format(acervoAsOfLayout) != day {
		return newValidationError("INVALID_PARAM: 'acervo_as_of' must be a day in the form YYYY-MM-DD")
	}
	if parsedDay.Year() < acervoAsOfMinYear || parsedDay.Year() > acervoAsOfMaxYear {
		return newValidationError("INVALID_PARAM: 'acervo_as_of' year must be between %d and %d",
			acervoAsOfMinYear, acervoAsOfMaxYear)
	}
	return nil
}
