package client

// acervo_test.go — the ADR-0048 L4 acervo contract through the real HTTP transport:
// scopes, `specializations`, the new response blocks, the subscription read, batch-content
// with scope=public_library, and the acervo_read_only refusal.
//
// Wire shapes copied from AnhurDB feat(acervo) fee3fa9c: server/model/acervo_search.go,
// server/model/record.go (SearchRequest.Specializations, RetrievalMeta.RefusedSpecializations
// / Acervo, SearchResult.ProvenanceDetail), handler/acervo_subscription.go (viewOf) and
// handler/search_scope_request.go (writeScopeLegError adds code acervo_read_only, HTTP 400).

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

const acervoSearchResponse = `{"results":[{"record":{"id":7,"uuid":"acervo-op1-trabalhista","summary":"Art. 1"},` +
	`"similarity":0.5,"provenance":"public_library","scope":"public_library",` +
	`"provenance_detail":{"integrator":"op1","especializacao":"trabalhista","acervo_version":"v000042","doc_key":"lei-1","tipo":"lei"}}],` +
	`"retrieval":{"degraded":false,"refused_specializations":["tributario"],` +
	`"acervo":{"ran":true,"degraded":false,"integrator":"op1","version":"v000042"}}}`

func TestSpecializationsReachTheWireOnlyWhenSet(t *testing.T) {
	var capturedBody map[string]interface{}
	server := searchServerWith(t, `{"results":[]}`, &capturedBody)
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	if _, searchErr := memoryClient.SearchPublicLibrary(context.Background(), "q", SessionsAll(),
		WithSpecializations("trabalhista", "civil")); searchErr != nil {
		t.Fatalf("SearchPublicLibrary: %v", searchErr)
	}
	if capturedBody["scope"] != SearchScopePublicLibrary {
		t.Fatalf("scope=%#v want %q", capturedBody["scope"], SearchScopePublicLibrary)
	}
	if !reflect.DeepEqual(capturedBody["specializations"], []interface{}{"trabalhista", "civil"}) {
		t.Fatalf("specializations=%#v — the option never reached the wire", capturedBody["specializations"])
	}

	capturedBody = nil
	if _, searchErr := memoryClient.SearchLibraryAll(context.Background(), "q", SessionsAll()); searchErr != nil {
		t.Fatalf("SearchLibraryAll: %v", searchErr)
	}
	if capturedBody["scope"] != SearchScopeLibraryAll {
		t.Fatalf("scope=%#v want %q", capturedBody["scope"], SearchScopeLibraryAll)
	}
	if _, present := capturedBody["specializations"]; present {
		t.Fatal("specializations was sent without being set; an omitted list is how the server picks HOME")
	}
}

func TestSpecializationsOutsideTheAcervoScopesAreRefusedLocally(t *testing.T) {
	requestReached := false
	server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
		requestReached = true
		_, _ = responseWriter.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	for _, scope := range []string{"sessions", "shared_all", "tenant_shared"} {
		_, searchErr := memoryClient.Search(context.Background(), "q", SessionsAll(),
			WithScope(scope), WithSpecializations("trabalhista"))
		if searchErr == nil {
			t.Fatalf("scope %q accepted specializations; the server refuses it (400)", scope)
		}
	}
	_, blankErr := memoryClient.SearchPublicLibrary(context.Background(), "q", SessionsAll(), WithSpecializations("  "))
	if blankErr == nil {
		t.Fatal("a blank especializacao name must be refused")
	}
	if requestReached {
		t.Fatal("a request reached the server; these refusals must be local")
	}
}

func TestAcervoResponseBlocksAreDecoded(t *testing.T) {
	server := searchServerWith(t, acervoSearchResponse, nil)
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	outcome, searchErr := memoryClient.SearchWithRetrieval(context.Background(), "q", SessionsAll(),
		WithScope(SearchScopePublicLibrary))
	if searchErr != nil {
		t.Fatalf("SearchWithRetrieval: %v", searchErr)
	}
	expectedProvenance := &AcervoProvenance{Integrator: "op1", Especializacao: "trabalhista", AcervoVersion: "v000042", DocKey: "lei-1", Tipo: "lei"}
	if !reflect.DeepEqual(outcome.Results[0].ProvenanceDetail, expectedProvenance) {
		t.Fatalf("provenance_detail=%+v want %+v", outcome.Results[0].ProvenanceDetail, expectedProvenance)
	}
	if !reflect.DeepEqual(outcome.Retrieval.RefusedSpecializations, []string{"tributario"}) {
		t.Fatalf("refused_specializations=%v", outcome.Retrieval.RefusedSpecializations)
	}
	expectedMeta := &AcervoLegMeta{Ran: true, Integrator: "op1", Version: "v000042"}
	if !reflect.DeepEqual(outcome.Retrieval.Acervo, expectedMeta) {
		t.Fatalf("acervo=%+v want %+v", outcome.Retrieval.Acervo, expectedMeta)
	}
}

// TestLibraryScopesAreExemptFromTheEmptyModeFailure: the server builds the retrieval meta by
// hand for both library scopes (Mode empty, like shared_all). mode=semantic must therefore
// warn, never fail with SERVER_TOO_OLD — while a single-store scope still fails loud.
func TestLibraryScopesAreExemptFromTheEmptyModeFailure(t *testing.T) {
	server := searchServerWith(t, `{"results":[],"retrieval":{"degraded":false}}`, nil)
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	for _, scope := range []string{SearchScopePublicLibrary, SearchScopeLibraryAll} {
		if _, searchErr := memoryClient.Search(context.Background(), "q", SessionsAll(),
			WithScope(scope), WithSearchMode(SearchModeSemantic)); searchErr != nil {
			t.Fatalf("scope %q failed loud on an empty retrieval.mode: %v", scope, searchErr)
		}
	}
	if _, searchErr := memoryClient.Search(context.Background(), "q", SessionsAll(),
		WithScope("tenant_shared"), WithSearchMode(SearchModeSemantic)); searchErr == nil {
		t.Fatal("a single-store scope must still fail loud when the server echoes no mode")
	}
}

func TestGetAcervoSubscription(t *testing.T) {
	var capturedPath, capturedMethod string
	server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
		capturedPath, capturedMethod = request.URL.Path, request.Method
		_, _ = responseWriter.Write([]byte(`{"integrator":"op1","home":["civil"],"consultable":null}`))
	}))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	subscription, readErr := memoryClient.GetAcervoSubscription(context.Background())
	if readErr != nil {
		t.Fatalf("GetAcervoSubscription: %v", readErr)
	}
	if capturedMethod != http.MethodGet || capturedPath != "/api/v1/acervo/subscription" {
		t.Fatalf("request = %s %s", capturedMethod, capturedPath)
	}
	if subscription.Integrator != "op1" || !reflect.DeepEqual(subscription.Home, []string{"civil"}) {
		t.Fatalf("subscription=%+v", subscription)
	}
	if subscription.Consultable == nil || len(subscription.Consultable) != 0 {
		t.Fatalf("consultable=%#v want an empty, non-nil list", subscription.Consultable)
	}
}

func TestBatchReadContentAcceptsPublicLibraryAndOthersRefuseIt(t *testing.T) {
	var capturedURL string
	server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
		capturedURL = request.URL.RequestURI()
		_, _ = responseWriter.Write([]byte(`{"7":"Art. 1 text","9":{"chapter_title":"C","text":"t"}}`))
	}))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	contents, batchErr := memoryClient.BatchReadContent(context.Background(), []int64{7, 9, 11}, WithRecordScope(RecordScopePublicLibrary))
	if batchErr != nil {
		t.Fatalf("BatchReadContent: %v", batchErr)
	}
	if capturedURL != "/api/v1/records/batch-content?scope=public_library" {
		t.Fatalf("url=%q", capturedURL)
	}
	if _, missingPresent := contents["11"]; missingPresent || len(contents) != 2 {
		t.Fatalf("contents=%v — an unsubscribed id must simply be absent", contents)
	}

	capturedURL = ""
	if _, getErr := memoryClient.Get(context.Background(), 7, WithRecordScope(RecordScopePublicLibrary)); getErr == nil {
		t.Fatal("Get accepted scope public_library; only batch-content answers it")
	}
	if updateErr := memoryClient.Delete(context.Background(), 7, WithRecordScope(RecordScopePublicLibrary)); updateErr == nil {
		t.Fatal("Delete accepted scope public_library")
	}
	if capturedURL != "" {
		t.Fatalf("a refused scope still sent %q", capturedURL)
	}
}

func TestAcervoReadOnlyIsTypedAndPlain400StaysGeneric(t *testing.T) {
	readOnlyMemory := sessionLimitStubServer(t, 400,
		`{"error":"scope \"public_library\": the public library (L4 acervo) is read-only","code":"acervo_read_only"}`)
	_, readOnlyErr := readOnlyMemory.Search(context.Background(), "q", SessionsAll(), WithScope(SearchScopePublicLibrary))
	var typedErr *AcervoReadOnlyError
	if !errors.As(readOnlyErr, &typedErr) || !errors.Is(readOnlyErr, ErrAcervoReadOnly) {
		t.Fatalf("err=%T %v want *AcervoReadOnlyError", readOnlyErr, readOnlyErr)
	}
	if typedErr.StatusCode() != 400 || typedErr.Kind() != KindInvalidRequest || typedErr.Retryable() {
		t.Fatalf("status=%d kind=%v retryable=%v", typedErr.StatusCode(), typedErr.Kind(), typedErr.Retryable())
	}
	var apiErr *APIError
	if !errors.As(readOnlyErr, &apiErr) {
		t.Fatal("the typed error must still unwrap to *APIError so old catch blocks keep working")
	}

	plainMemory := sessionLimitStubServer(t, 400, `{"error":"invalid scope"}`)
	_, plainErr := plainMemory.Search(context.Background(), "q", SessionsAll())
	if errors.Is(plainErr, ErrAcervoReadOnly) {
		t.Fatal("a 400 without the code must stay a generic *APIError")
	}
}
