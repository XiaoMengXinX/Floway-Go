package openairesponses

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestHostedSearchSettings(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		preview bool
	}{
		{"web_search", false}, {"web_search_2025_08_26", false}, {"web_search_preview", true}, {"web_search_preview_2025_03_11", true},
	} {
		for _, access := range []any{false, "cached", "indexed", true, "live"} {
			tool := j.NewObject(j.M("type", tc.kind), j.M("external_web_access", access), j.M("search_context_size", nil))
			raw, filters, problem, err := prepareToolsForShim([]wire.ToolEntry{{Path: "tools[0]", Tool: tool}})
			if err != nil || problem != nil || raw != tool || filters.Field("maxResults") != j.Int(20) || alphaSearchSettingsFromHosted(raw).Field("search_context_size") != nil {
				t.Fatal(tc, access, filters, problem, err)
			}
			want := !tc.preview && access != true && access != "live"
			if (filters.Field("indexOnly") == true) != want {
				t.Errorf("%s %v: indexOnly = %v", tc.kind, access, filters.Field("indexOnly"))
			}
		}
	}
}

func TestHostedSearchInputParams(t *testing.T) {
	const path = "input[0].tools[0]"
	for _, tc := range []struct {
		field  string
		value  any
		suffix string
	}{
		{"search_content_types", j.NewArray(), ".search_content_types"},
		{"image_settings", j.Int(3), ".image_settings"},
		{"image_settings", j.NewObject(j.M("max_results", j.Int(0))), ".image_settings.max_results"},
		{"image_settings", j.NewObject(j.M("caption", "y")), ".image_settings.caption"},
		{"search_context_size", "huge", ".search_context_size"},
		{"filters", j.Int(3), ""},
		{"filters", j.NewObject(j.M("allowed_domains", j.NewArray("x/y"))), ""},
	} {
		tool := j.NewObject(j.M("type", "web_search"), j.M(tc.field, tc.value))
		_, _, problem, err := prepareToolsForShim([]wire.ToolEntry{{Path: path, Tool: tool}})
		if err != nil || problem.Field("param") != path+tc.suffix {
			t.Errorf("%s: got %v, %v", tc.field, problem.Field("param"), err)
		}
	}
}

func TestHostedSearchEmptyReplay(t *testing.T) {
	for _, kind := range []string{"search", "open_page", "find_in_page"} {
		action := j.NewObject(j.M("type", kind), j.M("query", "x"))
		item := j.NewObject(j.M("action", action))
		data := j.NewObject(j.M("action", action), j.M("results", j.NewArray()))
		replay := j.NewObject(j.M("data", data))
		call, err := expandWebSearchCall(item, replay)
		if kind == "search" {
			if err != nil || !call.replay || call.output != "Search results for \"x\":\n\n(no results)" {
				t.Fatal(call, err)
			}
		} else if _, ok := err.(*j.TypeError); !ok || err.Error() != "Missing "+kind+" replay result" {
			t.Fatal(kind, err)
		}
		data.Set("outputText", "")
		call, err = expandWebSearchCall(item, replay)
		if err != nil || !call.replay || call.output != "" {
			t.Fatal(kind, call, err)
		}
	}
}

func TestHostedSearchAlphaFailure(t *testing.T) {
	e := &core.OperationError{Kind: core.FailureProtocol, Protocol: j.NewObject(j.M("error", j.NewObject(j.M("name", "UnsupportedLocalWebSearchFeatureError"), j.M("message", "nope"))))}
	round := &hostedRound{hostedLoop: &hostedLoop{ctx: t.Context()}}
	action := j.NewObject(j.M("type", "search"), j.M("query", "x"))
	result := settleSlot(round, action, func() (*j.Object, error) { return nil, parseAlphaUpstreamError(e) })()
	round.workers.Wait()
	want := j.NewObject(j.M("action", action), j.M("results", j.NewArray()), j.M("outputText", "Error: web_search failed: nope"))
	if !result.failed || !j.Equal(result.ir, want) {
		t.Fatal(result)
	}
}
