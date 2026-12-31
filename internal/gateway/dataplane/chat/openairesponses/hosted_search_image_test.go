package openairesponses

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestHostedWebSearchDeclaresEnabledQueryTypes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		types       j.Value
		text, image bool
	}{
		{"default", nil, true, false},
		{"image only", j.NewArray("image"), false, true},
		{"both", j.NewArray("text", "image"), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := j.NewObject(j.M("type", "web_search"), j.M("search_content_types", tc.types))
			if problem := validateHostedEntry(tool); problem != nil {
				t.Fatalf("unexpected problem: %v", problem)
			}
			decl := buildShimFunctionTool(recognizeWebSearchTool(tool), "web_search")
			props := obj(obj(decl, "parameters"), "properties")
			if props.Has("search_query") != tc.text || props.Has("image_query") != tc.image {
				t.Fatalf("wrong query types for %s", tc.name)
			}
		})
	}
	for _, types := range []j.Value{j.NewArray(), j.NewArray("video"), "image"} {
		tool := j.NewObject(j.M("type", "web_search"), j.M("search_content_types", types))
		if problem := validateHostedEntry(tool); problem.Field("param") != "tools[].search_content_types" {
			t.Errorf("did not reject content types %v: %v", types, problem)
		}
	}
}

func TestHostedImageOnlyUnsignedReplay(t *testing.T) {
	action := j.NewObject(j.M("type", "search"), j.M("query", "apple blossoms"))
	item := j.NewObject(j.M("action", action))
	history, err := expandWebSearchCallWithQuery(item, nil, "image_query")
	if err != nil || history.arguments != `{"image_query":[{"q":"apple blossoms"}]}` {
		t.Fatalf("wrong unsigned history: %#v, %v", history, err)
	}
	// A matching, already verified replay carries model feedback verbatim;
	// synthesizing an image query must not interfere with it.
	data := j.NewObject(j.M("action", action), j.M("results", j.NewArray()), j.M("outputText", "original feedback"))
	verified := j.NewObject(j.M("data", data))
	history, err = expandWebSearchCallWithQuery(item, verified, "image_query")
	if err != nil || !history.replay || history.output != "original feedback" {
		t.Fatalf("verified history was changed: %#v, %v", history, err)
	}
}
