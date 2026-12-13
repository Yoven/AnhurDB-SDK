package client

// content_integrity.go — one domain (F01, 2026-12-13): recognising the server's
// "stored content failed integrity verification" answer and classifying it as
// the one PERMANENT 5xx.
//
// Wire shape (AnhurDB server/handler/service_bridge.go → writeErrorCode):
// HTTP 500 {"error":"content_integrity","detail":"content failed integrity verification"}.
// The machine code travels in "error", not in a "code" key.

import "errors"

// ContentIntegrityCode is the server's body.error for a record whose stored
// bytes failed authenticated decryption (AES-GCM tag mismatch).
const ContentIntegrityCode = "content_integrity"

// ErrContentIntegrity is matched (errors.Is) by the 500 content_integrity
// answer. The concrete error is *APIError with StatusCode 500, Kind() server,
// Code ContentIntegrityCode and Retryable() false.
var ErrContentIntegrity = errors.New("anhurdb: content failed integrity verification")

// contentIntegrityFromResponse returns the typed integrity error for a 500
// whose JSON body names content_integrity, or nil for every other answer.
//
// Junior Tip [why only the code, never the sentence]: the "detail" text is for
// humans and may be reworded; the code is the contract. Matching on the
// sentence is the pattern 4.0.0 removed everywhere else (session limit, library
// collision), so this matches body.error exactly and nothing more.
//
// Junior Tip [why it must not be retryable]: GCM authentication is
// deterministic. The same ciphertext fails the same way on every read, so a
// caller that retries on "5xx" would loop forever on data that needs an
// operator (restore from a replica or backup), never another attempt.
func contentIntegrityFromResponse(statusCode int, responseBody []byte, excerpt string) *APIError {
	if statusCode != 500 {
		return nil
	}
	envelope, decoded := decodeErrorEnvelope(responseBody)
	if !decoded || envelope.code != ContentIntegrityCode {
		return nil
	}
	return &APIError{StatusCode: statusCode, Body: excerpt, Code: ContentIntegrityCode}
}
