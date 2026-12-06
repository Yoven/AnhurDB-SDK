package client

// acervo.go — the L4 acervo (ADR-0048): the two read-only search scopes, the
// `specializations` search option, and the tenant's own subscription read.
//
// One domain in one sentence: "everything the SDK adds so a consumer can search the
// shared public library and see where each hit came from".
//
// Junior Tip [the SDK never picks these scopes for you]: SearchShared (scope=shared_all)
// is unchanged and never reads the acervo. A consumer that wants it asks by name —
// SearchPublicLibrary or SearchLibraryAll — so an existing integration cannot start paying
// for (or leaking into) a plane it never asked for.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// SearchScopePublicLibrary reads ONLY the integrator acervo (L4).
	SearchScopePublicLibrary = "public_library"
	// SearchScopeLibraryAll reads L2 + L3 exactly as shared_all does, plus the L4.
	SearchScopeLibraryAll = "library_all"
)

// AcervoProvenance says which acervo document a public_library hit was read from.
// Mirrors server model.AcervoProvenance / anhurpb.v1.AcervoProvenance field-for-field.
type AcervoProvenance struct {
	// Integrator is the operator whose lake answered.
	Integrator string `json:"integrator"`
	// Especializacao is the partition the chunk belongs to.
	Especializacao string `json:"especializacao"`
	// AcervoVersion is the lake version that answered, e.g. "v000042".
	AcervoVersion string `json:"acervo_version"`
	// DocKey identifies the source document inside the lake.
	DocKey string `json:"doc_key"`
	// Tipo is the document class (lei, jurisprudencia, ...).
	Tipo string `json:"tipo"`
	// PageStart is the first page (1-based) of the source document this hit is on; 0 = no page
	// (the key is absent on the wire: server omitempty, and pages are 1-based so 0 is never real).
	PageStart int `json:"page_start,omitempty"`
	// PageEnd is the last page of the hit; 0 = no page.
	PageEnd int `json:"page_end,omitempty"`
	// HasPageImage says the page can be opened with GetAcervoPage.
	HasPageImage bool `json:"has_page_image,omitempty"`
	// PrevPage is the neighbouring previous page of the same document; 0 = none.
	PrevPage int `json:"page_prev,omitempty"`
	// NextPage is the neighbouring next page of the same document; 0 = none.
	NextPage int `json:"page_next,omitempty"`
	// DocumentTitle is the title of the publication ("" = unknown).
	DocumentTitle string `json:"document_title,omitempty"`
	// DocumentFilename is the original file name ("" = unknown).
	DocumentFilename string `json:"document_filename,omitempty"`
	// SourceURL is the document's official URL as the operator supplied it ("" = none). It is
	// DATA to cite: the SDK never fetches or follows it.
	SourceURL string `json:"source_url,omitempty"`
	// ValidFrom is the first day ("YYYY-MM-DD", UTC) the rule is in force; "" = no lower bound.
	ValidFrom string `json:"valid_from,omitempty"`
	// ValidTo is the last day, inclusive ("YYYY-MM-DD", UTC); "" = no upper bound.
	ValidTo string `json:"valid_to,omitempty"`
}

// AcervoLegMeta is the L4 leg's own report inside RetrievalMeta.Acervo.
// Mirrors server model.AcervoLegMeta / anhurpb.v1.AcervoLegMeta.
//
// Junior Tip [why not read Degraded/Reason of RetrievalMeta alone]: a consumer reads the
// `embedding_*` reasons as "no passages". An L4 outage is never written into that meaning;
// this block carries the leg's own facts.
type AcervoLegMeta struct {
	// Ran is true when the lake was searched.
	Ran bool `json:"ran"`
	// Degraded is true when the leg could not answer fully (or at all).
	Degraded bool `json:"degraded"`
	// Reason names why, when Degraded.
	Reason string `json:"reason,omitempty"`
	// Integrator is the lake that answered ("" when none was opened).
	Integrator string `json:"integrator,omitempty"`
	// Version is the acervo version that answered, e.g. "v000042".
	Version string `json:"version,omitempty"`
}

// AcervoSubscription is GET /api/v1/acervo/subscription: the especializacoes the
// authenticated tenant may read. A tenant with no subscription gets Integrator ""
// and two empty (never nil) lists.
type AcervoSubscription struct {
	// Integrator is the lake the tenant is subscribed to ("" = none).
	Integrator string `json:"integrator"`
	// Home are the especializacoes searched when a request names none.
	Home []string `json:"home"`
	// Consultable are the extra especializacoes a request may name.
	Consultable []string `json:"consultable"`
}

// WithSpecializations narrows an acervo search (scope public_library or library_all) to
// the named especializacoes. Omitted, the server reads the tenant's HOME list.
//
// A name the tenant may not read is NOT an error: the hits of the accepted names come
// back and RetrievalMeta.RefusedSpecializations lists the refused ones. Using it with any
// other scope is refused locally (INVALID_PARAM), exactly as the server refuses it.
func WithSpecializations(names ...string) SearchOption {
	return func(cfg *searchConfig) {
		cfg.specializations = append([]string(nil), names...)
	}
}

// isMultiLegScope reports whether the server answers this scope through the scoped-legs
// path, which leaves retrieval.mode empty by design (see verifySearchKnobsHonoured).
func isMultiLegScope(scope string) bool {
	switch scope {
	case searchScopeSharedAll, SearchScopePublicLibrary, SearchScopeLibraryAll:
		return true
	default:
		return false
	}
}

// validateSpecializationsForScope refuses `specializations` outside the two acervo
// scopes, and blank names inside them, before any request leaves.
func validateSpecializationsForScope(scope string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	if scope != SearchScopePublicLibrary && scope != SearchScopeLibraryAll {
		return newValidationError(
			"INVALID_PARAM: 'specializations' is only valid with scope %q or %q",
			SearchScopePublicLibrary, SearchScopeLibraryAll)
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return newValidationError("INVALID_PARAM: 'specializations' must not contain an empty name")
		}
	}
	return nil
}

// SearchPublicLibrary searches ONLY the integrator acervo (scope=public_library).
// sessions is mandatory — see Search; use WithSpecializations to name the partitions.
func (m *Memory) SearchPublicLibrary(ctx context.Context, query string, sessions []string, opts ...SearchOption) ([]SearchResult, error) {
	return m.Search(ctx, query, sessions, pinPlaneScope(opts, SearchScopePublicLibrary)...)
}

// SearchLibraryAll searches tenant_shared + client_shared + the acervo
// (scope=library_all). sessions is mandatory — see Search.
func (m *Memory) SearchLibraryAll(ctx context.Context, query string, sessions []string, opts ...SearchOption) ([]SearchResult, error) {
	return m.Search(ctx, query, sessions, pinPlaneScope(opts, SearchScopeLibraryAll)...)
}

// GetAcervoSubscription reads the authenticated tenant's own acervo subscription
// (GET /api/v1/acervo/subscription), so an integrator can validate its especializacao
// names before searching. Read-only; a read_only or l1_only key may call it.
func (m *Memory) GetAcervoSubscription(ctx context.Context) (*AcervoSubscription, error) {
	if m.conn == nil {
		return nil, ErrEmptyAPIKey
	}
	respBytes, err := m.conn.Get(ctx, "/api/v1/acervo/subscription", nil)
	if err != nil {
		return nil, err
	}
	var subscription AcervoSubscription
	if decodeErr := json.Unmarshal(respBytes, &subscription); decodeErr != nil {
		return nil, fmt.Errorf("parsing acervo subscription response: %w", decodeErr)
	}
	// The server never sends null lists; normalise anyway so a caller can range safely.
	if subscription.Home == nil {
		subscription.Home = []string{}
	}
	if subscription.Consultable == nil {
		subscription.Consultable = []string{}
	}
	return &subscription, nil
}
