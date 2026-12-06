package client

// acervo_page_test.go — the ADR-0049 page fields of AcervoProvenance and GetAcervoPage,
// through the real HTTP transport against an httptest server.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

const acervoPageHitJSON = `{"integrator":"op1","especializacao":"trabalhista","acervo_version":"v000042",` +
	`"doc_key":"sha256:abc123","tipo":"lei","page_start":3,"page_end":4,"has_page_image":true,` +
	`"page_prev":2,"page_next":5,"document_title":"CLT","document_filename":"clt.pdf"}`

func TestAcervoProvenanceDecodesEveryPageField(t *testing.T) {
	var provenance AcervoProvenance
	if decodeError := json.Unmarshal([]byte(acervoPageHitJSON), &provenance); decodeError != nil {
		t.Fatalf("decode: %v", decodeError)
	}
	if provenance.PageStart != 3 || provenance.PageEnd != 4 || !provenance.HasPageImage ||
		provenance.PrevPage != 2 || provenance.NextPage != 5 ||
		provenance.DocumentTitle != "CLT" || provenance.DocumentFilename != "clt.pdf" {
		t.Fatalf("page fields not decoded: %+v", provenance)
	}
}

func TestAcervoProvenanceWithoutPageFieldsIsNoPage(t *testing.T) {
	var provenance AcervoProvenance
	legacyJSON := `{"integrator":"op1","especializacao":"x","acervo_version":"v1","doc_key":"d","tipo":"lei"}`
	if decodeError := json.Unmarshal([]byte(legacyJSON), &provenance); decodeError != nil {
		t.Fatalf("decode: %v", decodeError)
	}
	if provenance.PageStart != 0 || provenance.PageEnd != 0 || provenance.HasPageImage ||
		provenance.PrevPage != 0 || provenance.NextPage != 0 ||
		provenance.DocumentTitle != "" || provenance.DocumentFilename != "" {
		t.Fatalf("absent page keys must decode to the no-page state: %+v", provenance)
	}
}

func TestGetAcervoPageBuildsURLAndReturnsBytes(t *testing.T) {
	var capturedURI, capturedKey string
	server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		capturedURI = httpRequest.RequestURI
		capturedKey = httpRequest.Header.Get("X-API-Key")
		responseWriter.Header().Set("Content-Type", "image/webp")
		_, _ = responseWriter.Write([]byte("RIFFwebp"))
	}))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))

	page, pageError := memoryClient.GetAcervoPage(context.Background(), "sha256:abc/def", 3, AcervoPageVariantThumb)
	if pageError != nil {
		t.Fatalf("GetAcervoPage: %v", pageError)
	}
	if capturedURI != "/api/v1/acervo/pages/sha256:abc%2Fdef/3?variant=thumb" {
		t.Fatalf("uri=%q", capturedURI)
	}
	if capturedKey != "k" {
		t.Fatalf("X-API-Key=%q", capturedKey)
	}
	if string(page.Content) != "RIFFwebp" || page.ContentType != "image/webp" {
		t.Fatalf("page=%q type=%q", page.Content, page.ContentType)
	}
}

func TestGetAcervoPageDefaultsToWebpAndReadsText(t *testing.T) {
	var capturedQuery string
	server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		capturedQuery = httpRequest.URL.RawQuery
		responseWriter.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = responseWriter.Write([]byte("Art. 1"))
	}))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))
	page, pageError := memoryClient.GetAcervoPage(context.Background(), "sha256:abc", 1, "")
	if pageError != nil || capturedQuery != "variant=webp" {
		t.Fatalf("err=%v query=%q", pageError, capturedQuery)
	}
	if page.ContentType != "text/plain; charset=utf-8" || string(page.Content) != "Art. 1" {
		t.Fatalf("page=%+v", page)
	}
}

func TestGetAcervoPageMapsStatuses(t *testing.T) {
	for _, testCase := range []struct {
		status int
		body   string
	}{{404, `{"error":"no such page","code":"page_not_found"}`}, {403, `{"error":"forbidden","code":"insufficient_scope"}`}} {
		server := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, _ *http.Request) {
			responseWriter.WriteHeader(testCase.status)
			_, _ = responseWriter.Write([]byte(testCase.body))
		}))
		memoryClient := NewMemory("k", WithURL(server.URL))
		_, pageError := memoryClient.GetAcervoPage(context.Background(), "sha256:abc", 1, "text")
		server.Close()
		var notFound *NotFoundError
		var authRefused *AuthRefusedError
		switch testCase.status {
		case 404:
			if !errors.Is(pageError, ErrNotFound) || !errors.As(pageError, &notFound) || notFound.Status != 404 {
				t.Fatalf("404 not mapped: %v", pageError)
			}
		case 403:
			if !errors.Is(pageError, ErrUnauthorized) || !errors.As(pageError, &authRefused) || authRefused.Status != 403 {
				t.Fatalf("403 not mapped: %v", pageError)
			}
		}
	}
}

func TestGetAcervoPageValidatesLocally(t *testing.T) {
	requestReached := false
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requestReached = true }))
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))
	for _, badCall := range []struct {
		docKey  string
		page    int
		variant string
	}{{"", 1, "webp"}, {"sha256:a", 0, "webp"}, {"sha256:a", -2, "webp"}, {"sha256:a", 1, "png"}} {
		_, pageError := memoryClient.GetAcervoPage(context.Background(), badCall.docKey, badCall.page, badCall.variant)
		var apiError *APIError
		if !errors.As(pageError, &apiError) || apiError.StatusCode != 400 {
			t.Fatalf("%+v: want local INVALID_PARAM, got %v", badCall, pageError)
		}
	}
	if requestReached {
		t.Fatal("a refused call must not leave the process")
	}
}
