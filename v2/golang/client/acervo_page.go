package client

// acervo_page.go — open ONE page of an L4 acervo hit: GET /api/v1/acervo/pages/{doc_key}/{page_number}.
//
// One domain in one sentence: "turn the page fields of an AcervoProvenance (DocKey, PageStart,
// HasPageImage) into the bytes of that page, as an image or as text".
//
// Junior Tip [the server answers every non-success exactly like a missing page]: an unsubscribed
// tenant, a bad parameter and a page that really is absent all return the same 404 on purpose (no
// existence oracle). So *NotFoundError here means "not for you, or not there" — never retry it.
// A 401/403 is an auth problem (*AuthRefusedError), a 503 is the lake being unavailable (retryable).

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Page variants the server serves (handler.pageVariantAllowList).
const (
	// AcervoPageVariantWebp is the full page image (image/webp). The server default.
	AcervoPageVariantWebp = "webp"
	// AcervoPageVariantThumb is the thumbnail of the page (image/webp).
	AcervoPageVariantThumb = "thumb"
	// AcervoPageVariantText is the extracted text of the page (text/plain; charset=utf-8).
	AcervoPageVariantText = "text"
)

// AcervoPage is one page read from the acervo.
type AcervoPage struct {
	// Content is the page bytes: a WebP image for webp/thumb, UTF-8 text for text.
	Content []byte
	// ContentType is the Content-Type the server sent, e.g. "image/webp".
	ContentType string
}

// GetAcervoPage opens one page of an acervo document the tenant is subscribed to.
//
// docKey is AcervoProvenance.DocKey ("sha256:<hex>" or a URL; it is path-escaped here, so a
// "/" inside it stays in ONE path segment). pageNumber is 1-based (AcervoProvenance.PageStart,
// PrevPage or NextPage). variant is one of the AcervoPageVariant* values; "" means webp.
// Refused locally (INVALID_PARAM, no request) for an empty docKey, pageNumber < 1 or an unknown variant.
func (m *Memory) GetAcervoPage(ctx context.Context, docKey string, pageNumber int, variant string) (*AcervoPage, error) {
	if m.conn == nil {
		return nil, ErrEmptyAPIKey
	}
	if variant == "" {
		variant = AcervoPageVariantWebp
	}
	if strings.TrimSpace(docKey) == "" {
		return nil, newValidationError("INVALID_PARAM: 'docKey' must not be empty")
	}
	if pageNumber < 1 {
		return nil, newValidationError("INVALID_PARAM: 'pageNumber' must be >= 1 (pages are 1-based), got %d", pageNumber)
	}
	if variant != AcervoPageVariantWebp && variant != AcervoPageVariantThumb && variant != AcervoPageVariantText {
		return nil, newValidationError("INVALID_PARAM: 'variant' must be %q, %q or %q, got %q",
			AcervoPageVariantWebp, AcervoPageVariantThumb, AcervoPageVariantText, variant)
	}
	requestPath := "/api/v1/acervo/pages/" + url.PathEscape(docKey) + "/" + strconv.Itoa(pageNumber)
	queryValues := url.Values{"variant": []string{variant}}
	httpRequest, requestError := m.conn.newRequest(ctx, http.MethodGet, m.conn.BaseURL+requestPath+"?"+queryValues.Encode(), nil)
	if requestError != nil {
		return nil, wrapRequestError("creating GET request", requestError)
	}
	m.conn.setAuthHeaders(httpRequest)
	httpResponse, doError := m.conn.HTTPClient.Do(httpRequest)
	if doError != nil {
		return nil, newTransportError(httpRequest.Method+" "+requestPath, doError)
	}
	// Junior Tip [header read BEFORE handleResponse]: handleResponse drains and closes the body;
	// the headers stay valid afterwards, and it applies the same status mapping and size cap
	// as every other data-plane read.
	contentType := httpResponse.Header.Get("Content-Type")
	content, responseError := m.conn.handleResponse(httpResponse, requestPath)
	if responseError != nil {
		return nil, responseError
	}
	return &AcervoPage{Content: content, ContentType: contentType}, nil
}
