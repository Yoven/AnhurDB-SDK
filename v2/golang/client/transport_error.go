package client

// transport_error.go — one domain: the error for a request that produced NO
// usable HTTP response (the server was unreachable, the deadline fired, the
// caller cancelled, or the body broke off after the headers).
//
// Split out of errors.go on 2026-12-13 (house 300-line cut) when the caller
// cancellation became its own classification (F02): errors.go owns what an
// HTTP ANSWER means, this file owns what the ABSENCE of an answer means.

import (
	"context"
	"errors"
	"fmt"
	"net"
)

// TransportError is returned when the request never produced a usable HTTP
// response: a timeout, a cancelled context, a connection failure, or a body
// that broke off after the headers arrived.
//
// Junior Tip [the trap this closes]: Go's analogue of the Python defect is
// letting context.DeadlineExceeded bubble up bare. It carries no status and its
// message says nothing about AnhurDB, so a caller cannot tell "the server
// rejected me" from "I never reached the server". Always wrap.
type TransportError struct {
	Op   string // e.g. "POST /api/v1/search"
	kind ErrorKind
	err  error
	// cancelledByCaller is true when the caller's own context was cancelled.
	// See newTransportError for why it is not a timeout.
	cancelledByCaller bool
}

// Error names the operation and what happened, never the URL or host.
func (e *TransportError) Error() string {
	if e.cancelledByCaller {
		return fmt.Sprintf("%s: request cancelled by the caller", e.Op)
	}
	if e.kind == KindTimeout {
		return fmt.Sprintf("%s: request timed out (the server may still have processed it)", e.Op)
	}
	return fmt.Sprintf("%s: could not reach AnhurDB", e.Op)
}

// Unwrap exposes the underlying cause and, for an unreachable server, the
// ErrConnectionFail sentinel.
//
// Junior Tip [why a slice]: errors.Is(err, client.ErrConnectionFail) was the
// documented check, but no code path ever returned that sentinel, so the
// branch never fired. Returning both errors keeps errors.Is(err,
// context.DeadlineExceeded) / net.Error checks on the cause working while
// making the documented sentinel true. Timeouts are excluded on purpose: "may
// have been processed" is not "could not connect". A caller cancellation is
// excluded for the same reason: the server may have been reached just fine.
func (e *TransportError) Unwrap() []error {
	if e.kind == KindTransport && !e.cancelledByCaller {
		return []error{ErrConnectionFail, e.err}
	}
	return []error{e.err}
}

// Kind is KindTimeout or KindTransport (a caller cancellation is KindTransport).
func (e *TransportError) Kind() ErrorKind { return e.kind }

// Retryable follows the kind, except for a caller cancellation: the caller
// chose to stop, so retrying the same call is never the SDK's advice.
func (e *TransportError) Retryable() bool {
	if e.cancelledByCaller {
		return false
	}
	return e.kind.Retryable()
}

// StatusCode is always 0: the request never produced a usable HTTP response.
func (e *TransportError) StatusCode() int { return 0 }

// newTransportError classifies a non-HTTP failure: a deadline (context or
// http.Client.Timeout) is KindTimeout; a caller cancellation is KindTransport,
// not retryable; everything else is KindTransport, retryable.
//
// Junior Tip [cancel is not a timeout, F02 2026-12-13]: until 4.2.0 a
// context.Canceled was reported as "request timed out", retryable. The caller
// who cancelled already knows why the request stopped; telling them to retry,
// and calling it a timeout, sent retry loops around their own shutdown. The
// deadline check runs FIRST on purpose: http.Client.Timeout surfaces as an
// error that matches context.DeadlineExceeded, and a stalled body read can
// carry both a deadline and a cancellation — the deadline is the real cause.
//
// SECURITY: never embed the URL — it carries the server address into logs.
func newTransportError(op string, err error) *TransportError {
	if errors.Is(err, context.DeadlineExceeded) {
		return &TransportError{Op: op, kind: KindTimeout, err: err}
	}
	if netErr, isNetError := err.(net.Error); isNetError && netErr.Timeout() {
		return &TransportError{Op: op, kind: KindTimeout, err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &TransportError{Op: op, kind: KindTransport, err: err, cancelledByCaller: true}
	}
	return &TransportError{Op: op, kind: KindTransport, err: err}
}
