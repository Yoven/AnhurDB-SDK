package client

import (
	"testing"

	"github.com/Yoven/AnhurDB-SDK/v2/golang/v4/models"
)

// ADR-0041: `document` is a served memory type. A server type missing from
// ListTypes silently shrinks the public taxonomy, so the SDK pins it.
func TestListTypesIncludesDocument(t *testing.T) {
	memory := &Memory{}
	typeCount := 0
	foundDocument := false
	for _, listedType := range memory.ListTypes() {
		typeCount++
		if listedType == models.TypeDocument {
			foundDocument = true
		}
	}
	if !foundDocument || typeCount != 14 {
		t.Fatalf("ListTypes() must serve 14 types including document, got %d (document=%v)", typeCount, foundDocument)
	}
}
