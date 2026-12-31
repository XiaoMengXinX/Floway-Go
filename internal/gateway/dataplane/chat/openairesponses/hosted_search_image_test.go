package openairesponses

import (
	ws "github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"strings"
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

func TestHostedImageSearchDiagnosticsFollowEnabledTypes(t *testing.T) {
	tool := j.NewObject(j.M("search_content_types", j.NewArray("image", "text")))
	plain := j.NewObject()
	for _, tc := range []struct {
		tool     *j.Object
		cmd      string
		contains string
		omits    string
	}{
		{tool, `{}`, "search_query[], image_query[], open[], find[]", ""},
		{plain, `{}`, "search_query[], open[], find[]", "image_query[]"},
		{tool, `{"image_query":[{"q":"art"}],"open":[{"ref_id":"https://example.test/"}]}`, "Batch search_query and image_query together. Send each open or find entry in a separate call.", ""},
		{tool, `{"image_query":[{}],"search_query":[{"q":"text"}]}`, "Batch search_query and image_query together.", ""},
		{plain, `{"search_query":[{"q":"art"}],"open":[{"ref_id":"https://example.test/"}]}`, "Multiple `search_query` entries are fine", "Batch search_query and image_query"},
		{tool, `{"search_query":[{"q":"art"}],"open":[{"ref_id":"https://example.test/"}]}`, "Multiple `search_query` entries are fine", "Batch search_query and image_query"},
		{tool, `{"image_query":{},"open":[{"ref_id":"https://example.test/"}]}`, "Batch search_query and image_query together.", ""},
		{tool, `{"image_query":null,"search_query":null,"foo":null}`, "search_query[], image_query[], open[], find[]", ""},
		{plain, `{"search_query":[],"open":null,"foo":null}`, "search_query[], open[], find[]", "image_query[]"},
	} {
		v, err := j.Parse(tc.cmd)
		if err != nil {
			t.Fatal(err)
		}
		ops := ws.ParseWebSearchOperations(v.(*j.Object)).Ops
		ir := hostedCommandDiagnostic(tc.tool, "web_search", ops)
		if ir == nil {
			t.Fatal("expected diagnostic", tc.cmd)
		}
		output := ws.RenderWebSearchCallOutput(ir)
		if !strings.Contains(output, tc.contains) || tc.omits != "" && strings.Contains(output, tc.omits) {
			t.Fatal(output)
		}
	}
	v, err := j.Parse(`{"image_query":[{}]}`)
	if err != nil {
		t.Fatal(err)
	}
	ops := ws.ParseWebSearchOperations(v.(*j.Object)).Ops
	if got := hostedCommandDiagnostic(tool, "web_search", ops); got != nil {
		t.Fatal("singleton should retain attempted operation", got)
	}
	ir, err := (&ws.Session{}).ExecuteHostedCommands(t.Context(), ops)
	if err != nil {
		t.Fatal(err)
	}
	action := obj(ir, "action")
	if str(action, "query") != "" || !j.Equal(action.Field("queries"), j.NewArray("")) || !strings.Contains(ws.RenderWebSearchCallOutput(ir), "Missing argument") {
		t.Fatal(ir)
	}
}
