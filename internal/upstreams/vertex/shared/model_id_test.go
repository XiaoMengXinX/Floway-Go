package shared

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestAssertManualModelExplicitUndefinedEndpoints(t *testing.T) {
	undefinedDecision := func() *j.Object {
		endpoints := j.NewObject()
		endpoints.Define("decision", j.Undefined)
		return endpoints
	}
	t.Run("missing kind", func(t *testing.T) {
		m := j.NewObject(j.M("upstreamModelId", "m"), j.M("endpoints", j.NewObject(j.M("geminiGenerateContent", j.NewObject()))))
		want := "model m has kind undefined; Vertex AI serves only generation and decision models"
		if err := AssertManualModel(m); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
	t.Run("decision with undefined decision", func(t *testing.T) {
		m := j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "decision"), j.M("endpoints", undefinedDecision()))
		want := "decision model m must declare the decision endpoint alone"
		if err := AssertManualModel(m); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
	t.Run("generation with undefined decision", func(t *testing.T) {
		m := j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "generation"), j.M("endpoints", undefinedDecision()))
		if err := AssertManualModel(m); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestAssertManualModelEndpointsKeys(t *testing.T) {
	raw, err := j.RawNumber("1.0")
	if err != nil {
		t.Fatal(err)
	}
	assertError := func(t *testing.T, err error, name, message string) {
		t.Helper()
		if err == nil {
			t.Fatalf("error = nil, want %s: %s", name, message)
		}
		gotName := "Error"
		if named, ok := err.(interface{ ErrorName() string }); ok {
			gotName = named.ErrorName()
		}
		if gotName != name || err.Error() != message {
			t.Fatalf("error = %T %s: %q, want %s: %s", err, gotName, err.Error(), name, message)
		}
	}
	t.Run("decision sibling undefined", func(t *testing.T) {
		endpoints := j.NewObject(j.M("decision", j.NewObject()))
		endpoints.Define("openaiChatCompletions", j.Undefined)
		m := j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "decision"), j.M("endpoints", endpoints))
		want := "decision model m must declare the decision endpoint alone"
		if err := AssertManualModel(m); err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})
	t.Run("raw kind", func(t *testing.T) {
		m := j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", raw), j.M("endpoints", j.NewObject(j.M("geminiGenerateContent", j.NewObject()))))
		assertError(t, AssertManualModel(m), "TypeError", "Cannot convert object to primitive value")
	})
	for _, tc := range []struct {
		name     string
		model    *j.Object
		wantName string
		want     string
	}{
		{"missing endpoints", j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "generation")), "TypeError", "Cannot convert undefined or null to object"},
		{"undefined endpoints", j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "decision"), j.M("endpoints", j.Undefined)), "TypeError", "Cannot convert undefined or null to object"},
		{"null endpoints", j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "generation"), j.M("endpoints", nil)), "TypeError", "Cannot convert undefined or null to object"},
		{"raw endpoints", j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "generation"), j.M("endpoints", raw)), "Error", "model m declares rawJSON; Vertex AI serves only openaiChatCompletions, anthropicMessages, geminiGenerateContent, decision"},
		{"array endpoints", j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "generation"), j.M("endpoints", j.NewArray(j.NewObject(j.M("a", j.Int(1)))))), "Error", "model m declares 0; Vertex AI serves only openaiChatCompletions, anthropicMessages, geminiGenerateContent, decision"},
		{"string endpoints", j.NewObject(j.M("upstreamModelId", "m"), j.M("kind", "generation"), j.M("endpoints", "ab")), "Error", "model m declares 0, 1; Vertex AI serves only openaiChatCompletions, anthropicMessages, geminiGenerateContent, decision"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertError(t, AssertManualModel(tc.model), tc.wantName, tc.want)
		})
	}
}
