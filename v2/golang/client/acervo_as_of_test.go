package client

// acervo_as_of_test.go — validity fields on the L4 hit and the `acervo_as_of` request day
// (ADR-0049 §9, amendment 2026-12-06 f).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func acervoHitJSON(extraDetail string) string {
	return `{"results":[{"record":{"id":7,"uuid":"u","summary":"Art. 1"},"similarity":0.5,` +
		`"provenance":"public_library","scope":"public_library",` +
		`"provenance_detail":{"integrator":"op1","especializacao":"trabalhista","acervo_version":"v1","doc_key":"d","tipo":"lei"` +
		extraDetail + `}}]}`
}

func TestAcervoValidityFieldsDecodeAndAbsentMeansNoBound(t *testing.T) {
	withBounds := searchServerWith(t, acervoHitJSON(
		`,"source_url":"https://example.org/lei","valid_from":"2020-01-01","valid_to":"2024-12-31"`), nil)
	defer withBounds.Close()
	outcome, searchErr := NewMemory("k", WithURL(withBounds.URL)).SearchWithRetrieval(
		context.Background(), "q", SessionsAll(), WithScope(SearchScopePublicLibrary))
	if searchErr != nil {
		t.Fatalf("search: %v", searchErr)
	}
	provenance := outcome.Results[0].ProvenanceDetail
	if provenance.SourceURL != "https://example.org/lei" || provenance.ValidFrom != "2020-01-01" || provenance.ValidTo != "2024-12-31" {
		t.Fatalf("validity fields not decoded: %+v", provenance)
	}

	withoutBounds := searchServerWith(t, acervoHitJSON(``), nil)
	defer withoutBounds.Close()
	outcome, searchErr = NewMemory("k", WithURL(withoutBounds.URL)).SearchWithRetrieval(
		context.Background(), "q", SessionsAll(), WithScope(SearchScopePublicLibrary))
	if searchErr != nil {
		t.Fatalf("search: %v", searchErr)
	}
	provenance = outcome.Results[0].ProvenanceDetail
	if provenance.SourceURL != "" || provenance.ValidFrom != "" || provenance.ValidTo != "" {
		t.Fatalf("absent keys must decode to the no-bound state: %+v", provenance)
	}
}

func TestAcervoAsOfReachesTheWireDistinctFromAsOf(t *testing.T) {
	var capturedBody map[string]interface{}
	server := searchServerWith(t, `{"results":[]}`, &capturedBody)
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	for _, scope := range []string{SearchScopePublicLibrary, SearchScopeLibraryAll} {
		capturedBody = nil
		_, searchErr := memoryClient.Search(context.Background(), "q", SessionsAll(),
			WithScope(scope), WithAcervoAsOf("2023-06-30"))
		if searchErr != nil {
			t.Fatalf("scope %q: %v", scope, searchErr)
		}
		if capturedBody["acervo_as_of"] != "2023-06-30" {
			t.Fatalf("scope %q: acervo_as_of=%#v", scope, capturedBody["acervo_as_of"])
		}
	}
	// Convenience methods expose it too, and an unset option is omitted.
	capturedBody = nil
	if _, searchErr := memoryClient.SearchLibraryAll(context.Background(), "q", SessionsAll()); searchErr != nil {
		t.Fatalf("search: %v", searchErr)
	}
	if _, present := capturedBody["acervo_as_of"]; present {
		t.Fatal("acervo_as_of sent without being set")
	}
	capturedBody = nil
	if _, searchErr := memoryClient.SearchPublicLibrary(context.Background(), "q", SessionsAll(),
		WithAcervoAsOf("2023-06-30")); searchErr != nil {
		t.Fatalf("search: %v", searchErr)
	}
	if capturedBody["acervo_as_of"] != "2023-06-30" {
		t.Fatalf("SearchPublicLibrary dropped acervo_as_of: %#v", capturedBody)
	}
}

func TestAcervoAsOfIsRefusedLocally(t *testing.T) {
	requestReached := false
	server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		requestReached = true
		_, _ = responseWriter.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	for _, scope := range []string{"sessions", "shared_all", "tenant_shared"} {
		if _, searchErr := memoryClient.Search(context.Background(), "q", SessionsAll(),
			WithScope(scope), WithAcervoAsOf("2023-06-30")); searchErr == nil {
			t.Fatalf("scope %q accepted acervo_as_of", scope)
		}
	}
	for _, badDay := range []string{"2026-1-5", "2026-01-05T00:00:00Z", " 2026-01-05", "1899-12-31", "2100-01-01", "not-a-date"} {
		if _, searchErr := memoryClient.SearchPublicLibrary(context.Background(), "q", SessionsAll(),
			WithAcervoAsOf(badDay)); searchErr == nil {
			t.Fatalf("malformed day %q was accepted", badDay)
		}
	}
	if requestReached {
		t.Fatal("a request reached the server; these refusals must be local")
	}
}
