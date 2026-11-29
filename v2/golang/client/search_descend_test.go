package client

// search_descend_test.go — ADR-0041: WithDescend reaches the wire only when asked, and the
// path / index / descend_used fields decode; the options that cannot honour it refuse it.

import (
	"context"
	"errors"
	"testing"
)

func TestWithDescendReachesTheWireOnlyWhenAsked(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		options []SearchOption
		want    bool
	}{{"omitted", nil, false}, {"set", []SearchOption{WithDescend()}, true}} {
		var captured map[string]interface{}
		server := searchServerWith(t, `{"results":[]}`, &captured)
		memoryClient := NewMemory("k", WithURL(server.URL))
		if _, searchError := memoryClient.Search(context.Background(), "q", SessionsAll(), testCase.options...); searchError != nil {
			t.Fatalf("%s: %v", testCase.name, searchError)
		}
		server.Close()
		_, present := captured["descend"]
		if present != testCase.want {
			t.Fatalf("%s: descend present = %v, want %v (omit-unless-set)", testCase.name, present, testCase.want)
		}
	}
}

func TestDescentFieldsDecode(t *testing.T) {
	server := searchServerWith(t, `{"results":[{"record":{"id":7,"type":"file"},"similarity":0.4,"path":[{"id":3,"type":"hub","summary":"h"},{"id":5,"type":"document","summary":"d"}]},{"record":{"id":8,"type":"fact"},"similarity":0.9}],
		"index":[{"id":3,"type":"hub","summary":"h"}],"retrieval":{"mode":"balanced","descend_used":true}}`, nil)
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))
	outcome, searchError := memoryClient.SearchWithRetrieval(context.Background(), "q", SessionsAll(), WithDescend())
	if searchError != nil {
		t.Fatalf("search: %v", searchError)
	}
	if len(outcome.Results[0].Path) != 2 || outcome.Results[0].Path[1].Type != "document" || len(outcome.Results[1].Path) != 0 {
		t.Fatalf("paths wrong: %+v", outcome.Results)
	}
	if len(outcome.Index) != 1 || outcome.Index[0].ID != 3 || outcome.Retrieval == nil || !outcome.Retrieval.DescendUsed {
		t.Fatalf("index / descend_used lost: %+v %+v", outcome.Index, outcome.Retrieval)
	}
}

func TestWithDescendIsRefusedByTheReadsThatCannotDescend(t *testing.T) {
	server := searchServerWith(t, `{"results":[]}`, nil)
	defer server.Close()
	memoryClient := NewMemory("k", WithURL(server.URL))
	_, smartError := memoryClient.SmartSearch(context.Background(), "q", SessionsAll(), 5, WithDescend())
	var unsupported *UnsupportedOptionError
	if !errors.As(smartError, &unsupported) {
		t.Fatalf("SmartSearch must refuse WithDescend, got %v", smartError)
	}
}
