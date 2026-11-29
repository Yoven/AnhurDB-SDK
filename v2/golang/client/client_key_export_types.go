package client

// client_key_export_types.go — request and response shapes of the client
// export surface (/api/v1/client/export*), plus the local rules applied before
// a request leaves the process. Field names are the server's
// (AnhurDB docs/API_CLIENT_EXPORT.md; server/handler/client_export*.go).
// Parity: Python client_key_export_types.py, TypeScript clientKeyExportTypes.ts.

import (
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"
)

// ExportScope selects what an export covers.
type ExportScope string

const (
	// ExportScopeClient exports every tenant of the client, its libraries and
	// the shared store. TenantID must be empty.
	ExportScopeClient ExportScope = "client"
	// ExportScopeTenant exports one tenant of the client. TenantID is required.
	ExportScopeTenant ExportScope = "tenant"
)

// ExportFormat selects the shape of the exported artefact.
type ExportFormat string

const (
	// ExportFormatPackage is the portable .anhur package (age-encrypted to
	// Recipients, or Plaintext). It is what the server does when no format is sent.
	ExportFormatPackage ExportFormat = "package"
	// ExportFormatEdge is the edge format, sealed with EdgeKey.
	ExportFormatEdge ExportFormat = "edge"
)

// Edge key length bounds, in bytes (server rule: 16..256).
const (
	ExportEdgeKeyMinBytes = 16
	ExportEdgeKeyMaxBytes = 256
)

// Export job statuses (docs/API_CLIENT_EXPORT.md section 2.2).
const (
	ExportStatusQueued    = "queued"
	ExportStatusRunning   = "running"
	ExportStatusSucceeded = "succeeded"
	ExportStatusFailed    = "failed"
	ExportStatusExpired   = "expired"
)

// ExportRequest is the body of CreateExport.
//
// Package format: set Recipients (1..10 age public recipients) or
// Plaintext=true, never both. Edge format: set EdgeKey (Format may be left
// empty), and neither Recipients nor Plaintext.
type ExportRequest struct {
	Scope      ExportScope
	TenantID   string
	Recipients []string
	Plaintext  bool
	// Format is "" (package, or edge when EdgeKey is set), "package" or "edge".
	Format ExportFormat
	// EdgeKey is a SECRET. It is never logged, never part of an error message
	// and is hidden from fmt verbs, %#v and slog (see String).
	EdgeKey string
}

// String hides the edge key from %v, %+v and %s.
//
// Junior Tip [why a Stringer on a request struct]: the commonest way a secret
// leaks is a debug line such as log.Printf("export: %+v", request). Go prints
// every field of a plain struct, so the key would land in the log file. A
// value-receiver String keeps the protection for both ExportRequest and
// *ExportRequest. GoString (%#v) and LogValue (slog) close the other two doors.
func (request ExportRequest) String() string {
	edgeKey := ""
	if request.EdgeKey != "" {
		edgeKey = "[redacted]"
	}
	return fmt.Sprintf("ExportRequest{Scope:%s TenantID:%s Recipients:%d Plaintext:%t Format:%s EdgeKey:%s}",
		request.Scope, request.TenantID, len(request.Recipients), request.Plaintext, request.Format, edgeKey)
}

// GoString hides the edge key from %#v.
func (request ExportRequest) GoString() string { return request.String() }

// LogValue hides the edge key from log/slog.
func (request ExportRequest) LogValue() slog.Value { return slog.StringValue(request.String()) }

// resolvedFormat is the format the request means: an EdgeKey implies edge.
func (request ExportRequest) resolvedFormat() ExportFormat {
	if request.Format == "" && request.EdgeKey != "" {
		return ExportFormatEdge
	}
	if request.Format == "" {
		return ExportFormatPackage
	}
	return request.Format
}

// validate applies the rules the server also enforces; the server stays
// authoritative (it additionally checks recipients and the tenant).
//
// Junior Tip [no value in a message]: a validation message may state a LENGTH
// but never the edge key or a prefix of it — error strings travel into logs,
// traces and bug reports.
func (request ExportRequest) validate() error {
	if request.Scope != ExportScopeClient && request.Scope != ExportScopeTenant {
		return newValidationError("INVALID_PARAM: client API: export scope must be \"client\" or \"tenant\"")
	}
	if request.Scope == ExportScopeTenant {
		if requestError := requireTenantID(request.TenantID); requestError != nil {
			return requestError
		}
	} else if request.TenantID != "" {
		return newValidationError("INVALID_PARAM: client API: tenant_id is not allowed with export scope \"client\"")
	}
	switch request.resolvedFormat() {
	case ExportFormatPackage:
		if request.EdgeKey != "" {
			return newValidationError("INVALID_PARAM: client API: edge_key requires format \"edge\"")
		}
	case ExportFormatEdge:
		if len(request.Recipients) > 0 || request.Plaintext {
			return newValidationError("INVALID_PARAM: client API: edge_key_exclusive: the edge format excludes recipients and plaintext")
		}
		if length := len(request.EdgeKey); length < ExportEdgeKeyMinBytes || length > ExportEdgeKeyMaxBytes {
			return newValidationError("INVALID_PARAM: client API: invalid_edge_key: edge_key must be %d to %d bytes (got %d)",
				ExportEdgeKeyMinBytes, ExportEdgeKeyMaxBytes, length)
		}
		if !utf8.ValidString(request.EdgeKey) {
			return newValidationError("INVALID_PARAM: client API: invalid_edge_key: edge_key must be valid UTF-8")
		}
	default:
		return newValidationError("INVALID_PARAM: client API: export format must be \"package\" or \"edge\"")
	}
	return nil
}

// wireBody builds the JSON object sent to the server. The package format
// omits "format" (what servers did before the edge format existed).
func (request ExportRequest) wireBody() map[string]interface{} {
	body := map[string]interface{}{"scope": string(request.Scope)}
	if request.TenantID != "" {
		body["tenant_id"] = request.TenantID
	}
	if request.resolvedFormat() == ExportFormatEdge {
		body["format"] = string(ExportFormatEdge)
		body["edge_key"] = request.EdgeKey
		return body
	}
	if len(request.Recipients) > 0 {
		body["recipients"] = request.Recipients
	}
	if request.Plaintext {
		body["plaintext"] = true
	}
	return body
}

// ExportJobStatus is the answer of ExportStatus (GET /api/v1/client/export/{job_id}).
type ExportJobStatus struct {
	JobID string
	// Status is one of the ExportStatus* constants.
	Status string
	Scope  string
	// Format is the artefact format ("package" or "edge"; "" from a server that
	// predates the field).
	Format         string
	Plaintext      bool
	CreatedAt      time.Time
	SizeBytes      int64
	ManifestSHA256 string
	// ExpiresAt is zero until the package exists.
	ExpiresAt   time.Time
	DownloadURL string
	// Error is the failure text of a "failed" job.
	Error string
}

// IsTerminal reports that the job will not change again.
func (status ExportJobStatus) IsTerminal() bool {
	switch status.Status {
	case ExportStatusSucceeded, ExportStatusFailed, ExportStatusExpired:
		return true
	}
	return false
}
