package openairesponses

import (
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	api "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

type resourceSources struct {
	request   *j.Object
	createdAt int64
	stored    bool
}

func stated(key string, a, b *j.Object, fallback any) any {
	if v := a.Field(key); !nullish(v) {
		return v
	}
	if v := b.Field(key); !nullish(v) {
		return v
	}
	return fallback
}
func observed(key string, a, b *j.Object) any {
	if v := a.Field(key); v != j.Undefined {
		return v
	}
	if v := b.Field(key); v != j.Undefined {
		return v
	}
	return nil
}
func completeTool(tool *j.Object) *j.Object {
	if tool.Field("type") != "function" {
		return tool
	}
	o := tool.ShallowCopy()
	for _, k := range []string{"description", "parameters", "strict"} {
		o.Set(k, observed(k, tool, nil))
	}
	return o
}
func completeText(text *j.Object) *j.Object {
	return with(text, "format", stated("format", text, nil, j.NewObject(j.M("type", "text"))))
}
func completeReasoning(v any) any {
	if v == nil {
		return nil
	}
	r, _ := jsvalue.OwnProperties(v)
	out := r.ShallowCopy()
	out.Set("effort", observed("effort", r, nil))
	out.Set("summary", observed("summary", r, nil))
	return out
}
func completeUsage(u any) *j.Object {
	if object, ok := u.(*j.Object); ok && object == nil {
		u = nil
	}
	members, _ := jsvalue.OwnProperties(u)
	o := members.ShallowCopy()
	o.Set("input_tokens_details", stated("input_tokens_details", o, nil, j.NewObject(j.M("cached_tokens", j.Int(0)))))
	o.Set("output_tokens_details", stated("output_tokens_details", o, nil, j.NewObject(j.M("reasoning_tokens", j.Int(0)))))
	return o
}
func completeUsageOrNull(u any) any {
	if object, ok := u.(*j.Object); ok && object == nil {
		return nil
	}
	if nullish(u) {
		return nil
	}
	return completeUsage(u)
}
func extractDefaults(payload *j.Object) (*j.Object, error) {
	v := payload.Field("instructions")
	if j.IsLazyText(v) {
		return nil, j.TypeErrorf("Response resource request defaults cannot retain spilled LazyText instructions")
	}
	out := without(payload, "input", "instructions")
	out.Set("instructions", v)
	return out, nil
}
func completeResource(up *j.Object, s resourceSources, terminal bool, now time.Time) (*j.Object, error) {
	r := up.ShallowCopy()
	r.Set("created_at", j.Int(s.createdAt))
	var completed any
	if terminal {
		completed = j.Int(now.Unix())
	}
	r.Set("completed_at", completed)
	r.Set("store", s.stored)
	r.Set("previous_response_id", observed("previous_response_id", s.request, nil))
	value := func(k string, fallback any) any { return stated(k, up, s.request, fallback) }
	tools, ok := value("tools", j.NewArray()).(*j.Array)
	if !ok {
		return nil, j.TypeErrorf("stated(...).map is not a function")
	}
	if err := checkItemTypes(tools); err != nil {
		return nil, err
	}
	r.Set("tools", mapObjects(tools, completeTool))
	r.Set("tool_choice", value("tool_choice", "auto"))
	r.Set("truncation", value("truncation", "disabled"))
	r.Set("parallel_tool_calls", value("parallel_tool_calls", true))
	text, _ := jsvalue.OwnProperties(value("text", nil))
	r.Set("text", completeText(text))
	for _, k := range []string{"top_p", "presence_penalty", "frequency_penalty", "top_logprobs", "temperature"} {
		var d int64
		if k == "top_p" || k == "temperature" {
			d = 1
		}
		r.Set(k, value(k, j.Int(d)))
	}
	r.Set("background", value("background", false))
	r.Set("service_tier", value("service_tier", "default"))
	r.Set("metadata", value("metadata", j.NewObject()))
	for _, k := range []string{"instructions", "max_output_tokens", "max_tool_calls", "safety_identifier", "prompt_cache_key"} {
		r.Set(k, observed(k, up, s.request))
	}
	r.Set("reasoning", completeReasoning(observed("reasoning", up, s.request)))
	r.Set("usage", completeUsageOrNull(up.Field("usage")))
	return r, nil
}
func completeEvent(e *j.Object, s resourceSources, now time.Time) (*j.Object, error) {
	if !lifecycle(str(e, "type")) {
		return e, nil
	}
	resource, err := completeResource(obj(e, "response"), s, api.IsTerminalEvent(e), now)
	if err != nil {
		return nil, err
	}
	return with(e, "response", resource), nil
}
