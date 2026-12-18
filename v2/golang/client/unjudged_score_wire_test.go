package client

// unjudged_score_wire_test.go — wire-level proof of the "explicit score 0 means
// unjudged" rule on EVERY Go write path that computes `weight` from `score`
// (Create and the Add regular/records path). Omitted-score behaviour (score 5,
// weight 0.5) is the pre-existing contract and is re-asserted here only as a
// regression guard next to the new cases; the original assertions in
// add_options_test.go stay untouched.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// captureRecordsBody runs writeCall against a fake server and returns the JSON
// body of the single POST /api/v1/records it received.
func captureRecordsBody(t *testing.T, writeCall func(memory *Memory) error) map[string]interface{} {
	t.Helper()
	var capturedBody map[string]interface{}
	fakeServer := httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, httpRequest *http.Request) {
		rawBody, readError := io.ReadAll(httpRequest.Body)
		if readError != nil {
			t.Errorf("reading request body: %v", readError)
		}
		if unmarshalError := json.Unmarshal(rawBody, &capturedBody); unmarshalError != nil {
			t.Errorf("request body is not JSON: %v", unmarshalError)
		}
		_, _ = io.WriteString(responseWriter, `{"id":1}`)
	}))
	defer fakeServer.Close()

	memory := NewMemory("test-key", WithURL(fakeServer.URL))
	if writeError := writeCall(memory); writeError != nil {
		t.Fatalf("write failed: %v", writeError)
	}
	if capturedBody == nil {
		t.Fatal("no request body captured")
	}
	return capturedBody
}

// TestScoreWeightRuleOnEveryWritePath is table-driven over both write paths and
// the three score situations (explicit 0, explicit 7, omitted).
func TestScoreWeightRuleOnEveryWritePath(t *testing.T) {
	type writePath struct {
		name string
		call func(memory *Memory, scoreOptionValue *int) error
	}
	writePaths := []writePath{
		{"Create", func(memory *Memory, scoreOptionValue *int) error {
			var createOptions []CreateOption
			if scoreOptionValue != nil {
				createOptions = append(createOptions, WithCreateScore(*scoreOptionValue))
			}
			_, createError := memory.Create(context.Background(), "sess-1", "text", createOptions...)
			return createError
		}},
		{"Add regular", func(memory *Memory, scoreOptionValue *int) error {
			addOptions := []AddOption{WithMode("regular"), WithSessionID("sess-1")}
			if scoreOptionValue != nil {
				addOptions = append(addOptions, WithScore(*scoreOptionValue))
			}
			_, addError := memory.Add(context.Background(), "text", addOptions...)
			return addError
		}},
		{"Add pinned score", func(memory *Memory, scoreOptionValue *int) error {
			// WithScore pins the records door even in the default ingest mode.
			addOptions := []AddOption{WithSessionID("sess-1")}
			if scoreOptionValue != nil {
				addOptions = append(addOptions, WithScore(*scoreOptionValue))
			} else {
				addOptions = append(addOptions, WithMode("regular"))
			}
			_, addError := memory.Add(context.Background(), "text", addOptions...)
			return addError
		}},
	}
	explicitZero, explicitSeven := 0, 7
	scoreCases := []struct {
		name         string
		scoreOption  *int
		expectScore  float64
		expectWeight float64
	}{
		{"explicit zero is unjudged", &explicitZero, 0, 0.5},
		{"explicit seven is unchanged", &explicitSeven, 7, 0.7},
		{"omitted keeps the default 5", nil, 5, 0.5},
	}
	for _, path := range writePaths {
		for _, scoreCase := range scoreCases {
			t.Run(path.name+"/"+scoreCase.name, func(t *testing.T) {
				body := captureRecordsBody(t, func(memory *Memory) error {
					return path.call(memory, scoreCase.scoreOption)
				})
				if body["score"] != scoreCase.expectScore {
					t.Errorf("score on the wire = %v, want %v", body["score"], scoreCase.expectScore)
				}
				if body["weight"] != scoreCase.expectWeight {
					t.Errorf("weight on the wire = %v, want %v", body["weight"], scoreCase.expectWeight)
				}
			})
		}
	}
}

// TestWeightSeedForScoreRule pins the single rule function directly, including
// the boundary and the negative-score behaviour that must stay as it was.
func TestWeightSeedForScoreRule(t *testing.T) {
	ruleCases := []struct {
		score    int
		expected float64
	}{
		{0, unjudgedWeightSeed},
		{1, 0.1},
		{5, 0.5},
		{10, 1.0},
		{-3, -0.3}, // negative scores keep today's score/10; the engine clamps.
	}
	for _, ruleCase := range ruleCases {
		if got := weightSeedForScore(ruleCase.score); got != ruleCase.expected {
			t.Errorf("weightSeedForScore(%d) = %v, want %v", ruleCase.score, got, ruleCase.expected)
		}
	}
	if unjudgedWeightSeed != 0.5 {
		t.Errorf("unjudgedWeightSeed = %v, want the engine prior 0.5", unjudgedWeightSeed)
	}
}
