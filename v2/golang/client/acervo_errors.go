package client

// acervo_errors.go — the typed answer to a write aimed at the read-only L4 acervo
// (ADR-0048): HTTP 400 {"error": "...", "code": "acervo_read_only"} on REST, and
// InvalidArgument + ErrorInfo reason ACERVO_READ_ONLY on gRPC (no SDK speaks gRPC).

import (
	"errors"
	"fmt"
)

// AcervoReadOnlyCode is the machine-readable "code" of the refusal
// (server service.AcervoReadOnlyErrorCode).
const AcervoReadOnlyCode = "acervo_read_only"

// ErrAcervoReadOnly matches every *AcervoReadOnlyError.
var ErrAcervoReadOnly = errors.New("anhurdb: the public library (acervo) is read-only")

// AcervoReadOnlyError: a write named scope public_library or library_all. Not retryable:
// the acervo is published by the integrator through the lake, never through a tenant API.
//
// Junior Tip [why typed and not a plain 400]: a 400 is "your request is malformed"; this
// one is "the plane you named cannot be written, ever". The code lets a caller stop
// retrying and fix its scope instead of reading the sentence.
type AcervoReadOnlyError struct {
	// Status is the HTTP status the server used (always 400).
	Status        int
	ServerMessage string
	response      *APIError
}

func (readOnlyErr *AcervoReadOnlyError) Error() string {
	return fmt.Sprintf("AnhurDB refused the write (HTTP %d): %s (the acervo is read-only; not retryable)",
		readOnlyErr.Status, truncateErrorBody(readOnlyErr.ServerMessage))
}

// Unwrap lets errors.Is(err, ErrAcervoReadOnly) and errors.As(err, **APIError) match.
func (readOnlyErr *AcervoReadOnlyError) Unwrap() []error {
	return []error{ErrAcervoReadOnly, readOnlyErr.response}
}

// StatusCode returns the HTTP status the server used.
func (readOnlyErr *AcervoReadOnlyError) StatusCode() int { return readOnlyErr.Status }

// Kind follows the status (invalid_request for the 400 the server sends).
func (readOnlyErr *AcervoReadOnlyError) Kind() ErrorKind { return KindFor(readOnlyErr.Status) }

// Retryable is always false.
func (readOnlyErr *AcervoReadOnlyError) Retryable() bool { return false }
