package client

import (
	"errors"
	"fmt"
)

var (
	// ErrUnauthorized is matched (errors.Is) by every 401/403. The concrete error
	// is *AuthRefusedError, which carries the server's reason (auth_refused.go).
	ErrUnauthorized = errors.New("authentication failed: invalid API key")

	// ErrInvalidQuery is returned when the server rejects the request as malformed (400/422).
	ErrInvalidQuery = errors.New("invalid query request")

	// ErrConnectionFail is matched (errors.Is) by a *TransportError of kind
	// KindTransport: the request never produced an HTTP response because the
	// server could not be reached. A timeout (KindTimeout) does NOT match — the
	// server may have received and processed that request.
	ErrConnectionFail = errors.New("failed to connect to AnhurDB server")

	// ErrServerError is returned for 5xx responses from the server.
	ErrServerError = errors.New("internal server error")

	// ErrNotFound is returned when the requested resource does not exist (404).
	ErrNotFound = errors.New("resource not found")

	// ErrEmptyInput is matched (errors.Is) by every local refusal of an empty
	// required text argument (query, content, type). The concrete error is a
	// client-side *APIError (400, invalid_request) naming the method and the
	// argument; never compare with ==.
	ErrEmptyInput = errors.New("input cannot be empty")

	// ErrEmptyAPIKey is returned by every call on a Memory/ClientAPI built
	// without a usable API key. It is ONE comparable value (== and errors.Is
	// both work) and a client-side *APIError: 400, invalid_request, not
	// retryable.
	//
	// Junior Tip [why a typed sentinel, 2026-12-13]: it used to be a bare
	// errors.New, so a caller's "is retrying worth it?" branch found no Kind and
	// no Retryable and fell into its default — a missing key looked transient.
	// Keeping it a single pointer value (not a new error per call) preserves
	// every existing `err == ErrEmptyAPIKey` check. Treat it as read-only.
	ErrEmptyAPIKey error = &APIError{StatusCode: 400, Body: "api_key is required", clientSide: true}

	// ErrUnsupportedOption is returned when a caller passes a ReadOption to a
	// method whose endpoint does not parse the parameter that option carries.
	//
	// Junior Tip [why refusing beats forwarding, 2026-09-14]: ReadOption is one
	// shared type across ~20 knobs, so EVERY option compiles at EVERY read call
	// site. Before this error, fourteen methods wrote `_ = opts` and threw the
	// caller's request away; the ones that did forward sent keys the handler
	// never reads. Either way the server answers HTTP 200 and the caller reads
	// a result that silently ignored what they asked for — the exact
	// "absence read as success" failure this SDK keeps paying for. An option the
	// endpoint cannot honour now fails BEFORE the request leaves the process.
	// Use errors.Is(err, ErrUnsupportedOption) to detect it.
	ErrUnsupportedOption = errors.New("anhurdb: option not supported by this method")
)

// UnsupportedOptionError names the exact option, the method that refused it,
// and what the endpoint does honour, so the caller can fix the call without
// reading the handler.
type UnsupportedOptionError struct {
	// Option is the constructor name the caller wrote, e.g. "WithSince".
	Option string
	// Method is the SDK method that refused it, e.g. "Walk".
	Method string
	// Honoured is the one-line statement of what the endpoint does parse,
	// e.g. "POST /api/v1/walk honours as_of only".
	Honoured string
}

func (e *UnsupportedOptionError) Error() string {
	return fmt.Sprintf("anhurdb: %s is not supported by %s — %s", e.Option, e.Method, e.Honoured)
}

// Unwrap lets errors.Is(err, ErrUnsupportedOption) match every instance.
func (e *UnsupportedOptionError) Unwrap() error { return ErrUnsupportedOption }

// Kind is invalid_request: the call was refused before any request left, for a
// reason the caller must fix in code (F03, 2026-12-13).
func (e *UnsupportedOptionError) Kind() ErrorKind { return KindInvalidRequest }

// Retryable is false: the same options are refused on every call.
func (e *UnsupportedOptionError) Retryable() bool { return false }

// StatusCode is 400, the status the contract assigns to a local refusal.
func (e *UnsupportedOptionError) StatusCode() int { return 400 }

// NotFoundError is the HTTP 404 answer: the route or the resource does not
// exist. Path is the API path that was requested (no base URL, no query).
//
// Junior Tip [why a type and not the bare sentinel, 2026-11-21]: the bare
// ErrNotFound carried no status and no path, so a log line said "resource not
// found" without saying WHICH request — while Python and TypeScript printed
// "Resource not found (HTTP 404): <path>". The message is now byte-identical
// in the three SDKs, and Unwrap keeps errors.Is(err, ErrNotFound) true, so
// every caller that branched on the sentinel (upload wait grace, the plugin's
// delivery retry, add's /ingest 404) keeps working unchanged. Never compare
// with == ErrNotFound: that was never the contract and now it is false.
type NotFoundError struct {
	// Status is the HTTP status the server used (always 404).
	Status int
	// Path is the requested API path, quoted in Error().
	Path string
}

func (notFoundErr *NotFoundError) Error() string {
	return fmt.Sprintf("Resource not found (HTTP %d): %s", notFoundErr.Status, notFoundErr.Path)
}

// Unwrap lets errors.Is(err, ErrNotFound) match every *NotFoundError.
func (notFoundErr *NotFoundError) Unwrap() error { return ErrNotFound }

// StatusCode returns the HTTP status the server used (404).
func (notFoundErr *NotFoundError) StatusCode() int { return notFoundErr.Status }

// Kind is not_found.
func (notFoundErr *NotFoundError) Kind() ErrorKind { return KindFor(notFoundErr.Status) }

// Retryable is false: the same path is missing on the next call too.
func (notFoundErr *NotFoundError) Retryable() bool { return false }

// APIError wraps an HTTP status code with the response body for debugging.
type APIError struct {
	StatusCode int
	Body       string
	// Code is the server's machine code when the SDK recognised one that changes
	// the classification (today only ContentIntegrityCode); "" otherwise.
	Code string
	// clientSide marks an error the SDK raised BEFORE any request left the
	// process, for a rule the server would also have enforced. See
	// newValidationError for why it exists and what it changes.
	clientSide bool
	// sentinel is the package sentinel this refusal also matches through
	// errors.Is (today only ErrEmptyInput); nil for every other *APIError.
	sentinel error
}

func (e *APIError) Error() string {
	// Junior Tip [why a client-side rejection prints its body verbatim,
	// 2026-09-05]: the "INVALID_PARAM: ..." strings this SDK raises for a bad
	// session filter or an unknown search mode are a PINNED cross-SDK invariant —
	// Python (AnhurError) and TypeScript (AnhurError) raise the byte-identical
	// message, and tests in all three repositories compare it exactly. Rendering
	// it as "AnhurDB API error (HTTP 400): INVALID_PARAM: ..." would keep Go
	// compiling and silently break that three-way agreement, which is exactly
	// the kind of drift nobody notices until an agent parses the message.
	// So the STRING stays what it always was; what is new is that the error is
	// now a *APIError, so errors.As gives callers StatusCode/Kind()/Retryable()
	// where before they got a bare fmt.Errorf and had to match on text.
	if e.clientSide {
		return e.Body
	}
	return fmt.Sprintf("AnhurDB API error (HTTP %d): %s", e.StatusCode, e.Body)
}

// newValidationError builds the typed error for a rule the SDK enforces locally.
//
// StatusCode is 400 on purpose: it is the status this very request WOULD have
// come back with had it been allowed to leave (the server answers 400 for the
// same INVALID_PARAM conditions). That makes Kind() report KindInvalidRequest
// and Retryable() report false — both correct, and both unreachable before,
// because these errors used to be bare fmt.Errorf values with no status at all.
func newValidationError(format string, args ...interface{}) *APIError {
	return &APIError{
		StatusCode: 400,
		Body:       fmt.Sprintf(format, args...),
		clientSide: true,
	}
}

// newEmptyInputError is the local refusal of an empty required text argument:
// "INVALID_PARAM: <Method>: <argument> must not be empty", 400, and still
// errors.Is(err, ErrEmptyInput) for callers that branched on the old sentinel.
func newEmptyInputError(method, argument string) *APIError {
	refusal := newValidationError("INVALID_PARAM: %s: %s must not be empty", method, argument)
	refusal.sentinel = ErrEmptyInput
	return refusal
}

// ── Error classification (parity with the Python/TypeScript SDKs) ───────────
//
// Junior Tip [why kinds and not just sentinels, 2026-08-13]: a benchmark run
// died on an error carrying no message and no status — a timeout that escaped
// the client's error handling. Callers cannot decide anything from that. Every
// error the SDK returns must answer one question: is retrying this worth it?
//
// Retryable does NOT mean the SDK retries writes for you. A timeout on a write
// means the server may or may not have committed it, so the idempotency
// decision stays with the caller. See SDK_ERROR_CONTRACT.md.

// ErrorKind classifies a failure so callers branch on meaning, not on strings.
type ErrorKind string

const (
	KindAuth           ErrorKind = "auth"
	KindInvalidRequest ErrorKind = "invalid_request"
	KindNotFound       ErrorKind = "not_found"
	KindConflict       ErrorKind = "conflict"
	KindRateLimited    ErrorKind = "rate_limited"
	KindUnavailable    ErrorKind = "unavailable"
	KindTimeout        ErrorKind = "timeout"
	KindTransport      ErrorKind = "transport"
	KindServer         ErrorKind = "server"
)

// Retryable reports whether repeating the same call could produce a different
// result. Note this is about the transport, not about safety: retrying a write
// after a timeout may duplicate it.
func (k ErrorKind) Retryable() bool {
	switch k {
	case KindRateLimited, KindUnavailable, KindTimeout, KindTransport, KindServer:
		return true
	default:
		return false
	}
}

// KindFor classifies an HTTP status. StatusCode 0 means the request never
// reached the server.
func KindFor(statusCode int) ErrorKind {
	switch {
	case statusCode == 0:
		return KindTransport
	case statusCode == 401 || statusCode == 403:
		return KindAuth
	case statusCode == 404:
		return KindNotFound
	case statusCode == 409:
		return KindConflict
	case statusCode == 429:
		return KindRateLimited
	case statusCode == 503:
		return KindUnavailable
	case statusCode >= 400 && statusCode < 500:
		return KindInvalidRequest
	default:
		return KindServer
	}
}

// Kind returns the classification of this API error.
func (e *APIError) Kind() ErrorKind { return KindFor(e.StatusCode) }

// Retryable reports whether this error is worth retrying.
//
// Junior Tip [the one 5xx that is permanent, F01 2026-12-13]: "status >= 500 is
// retryable" holds because a 5xx usually means the server tripped and may
// recover. A content_integrity 500 means the stored bytes failed authenticated
// decryption: the same bytes fail the same way on every read, so the contract
// carves it out. See content_integrity.go.
func (e *APIError) Retryable() bool {
	if e.Code == ContentIntegrityCode {
		return false
	}
	return e.Kind().Retryable()
}

// Unwrap exposes the sentinel a local refusal also matches (ErrEmptyInput), so
// errors.Is keeps working for callers written before the refusal was typed.
func (e *APIError) Unwrap() error { return e.sentinel }

// Is lets errors.Is(err, ErrContentIntegrity) match the integrity 500 without
// a second error type: the classification lives in Code.
func (e *APIError) Is(target error) bool {
	return target == ErrContentIntegrity && e.Code == ContentIntegrityCode
}
