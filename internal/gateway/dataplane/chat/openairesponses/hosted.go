package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonrepair"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func hObj(v any) *j.Object     { o, _ := v.(*j.Object); return o }
func hArr(v any) *j.Array      { a, _ := v.(*j.Array); return a }
func hType(o *j.Object) string { return str(o, "type") }
func hostedProblem(message string, param, code any) *j.Object {
	return j.NewObject(j.M("message", message), j.M("param", param), j.M("code", code))
}

type hostedTool struct {
	base, name     string
	matches        func(*j.Object) bool
	recognize      func(*j.Object) *j.Object
	build          func(*j.Object, string) *j.Object
	expand         func(*j.Object, *j.Object) (historyCall, error)
	itemType       string
	dispatch       func(*hostedRound, *j.Object) (*hostedSlot, error)
	canonical      *j.Object
	originalChoice *j.Object
}
type hostedRequest struct {
	payload        *j.Object
	canonicalInput *j.Array
	active         []*hostedTool
	dispatchers    map[string]*hostedTool
	codec          roundtrip.SidecarCodec
	services       *common.GatewayServices
}
type hostedRegistration func(context.Context, *hostedRequest, []wire.ToolEntry) (*hostedTool, *j.Object, error)

var hostedToolRegistrations = []struct {
	option  string
	prepare hostedRegistration
}{
	{"openaiResponsesWebSearch", webSearchHostedTool},
	{"openaiResponsesImageGeneration", imageGenerationHostedTool},
}

func prepareHostedToolsRequest(ctx context.Context, req p.Record, services *common.GatewayServices) (*hostedRequest, *j.Object, error) {
	model := core.RequestModel.Get(req)
	target, err := TargetPicker.Pick(obj(model, "endpoints"))
	if err != nil {
		return nil, nil, err
	}
	return prepareHostedToolsRequestForTarget(ctx, req, services, target)
}

func prepareHostedToolsRequestForTarget(ctx context.Context, req p.Record, services *common.GatewayServices, target core.ProtocolOp) (*hostedRequest, *j.Object, error) {
	model := core.RequestModel.Get(req)
	var err error
	options := obj(model, "options")
	r := &hostedRequest{payload: core.ObjectPayload.Get(req), services: services, dispatchers: make(map[string]*hostedTool)}
	var entries []wire.ToolEntry
	var collected bool
	for _, registration := range hostedToolRegistrations {
		if target == core.OpenAIResponses && options.Field(registration.option) != "shim" {
			continue
		}
		if !collected {
			if tools := r.payload.Field("tools"); !nullish(tools) && hArr(tools) == nil {
				return nil, nil, j.TypeErrorf("(payload.tools ?? []).map is not a function or its return value is not iterable")
			}
			entries, err = wire.CollectToolEntries(r.payload)
			if err != nil {
				return nil, nil, err
			}
			for _, entry := range entries {
				if entry.Tool == nil {
					return nil, nil, j.TypeErrorf("Cannot read properties of null (reading 'type')")
				}
			}
			collected = true
		}
		tool, problem, err := registration.prepare(ctx, r, entries)
		if err != nil || problem != nil {
			return nil, problem, err
		}
		if tool != nil {
			r.active = append(r.active, tool)
		}
	}
	if len(r.active) == 0 {
		return nil, nil, nil
	}
	choice := r.payload.Field("tool_choice")
	for _, tool := range r.active {
		tools := arr(r.payload, "tools")
		input := arr(r.payload, "input")
		tool.name, err = resolveServerToolName(tool.base, tools, input, hObj(choice))
		if err != nil {
			return nil, nil, err
		}
		if tool.dispatch != nil && tool.name != tool.base && hObj(choice) != nil && !clientCallableUsesName(tool.base, tools) && !historicalClientCallableUsesName(tool.base, input) {
			renamed := mapToolSelectors(hObj(choice), func(selector *j.Object) *j.Object {
				if hType(selector) == "function" && selector.Field("name") == tool.base && selector.Field("namespace") == j.Undefined {
					next := selector.ShallowCopy()
					next.Set("name", tool.name)
					return next
				}
				return selector
			})
			if renamed != choice {
				tool.originalChoice = hObj(choice)
				choice = renamed
			}
		}
		if tool.dispatch != nil {
			r.payload, err = rewriteHostedDeclarations(r.payload, tool)
			if err != nil {
				return nil, nil, err
			}
			if tool.canonical != nil {
				value, err := j.UnspillAll(ctx, tool.canonical, services.FileStore, nil)
				if err != nil {
					return nil, nil, err
				}
				tool.canonical = value.(*j.Object)
			}
			r.dispatchers[tool.name] = tool
		}
		if tool.originalChoice == nil {
			tool.originalChoice = hostedToolChoiceToRestore(hObj(choice), tool)
		}
	}
	r.payload = r.payload.ShallowCopy()
	if choice != j.Undefined {
		r.payload.Set("tool_choice", rewriteHostedToolChoice(choice, r.active))
	}
	factory, err := chatcommon.SidecarCodecFactoryFor(services.Auth)
	if err != nil {
		return nil, nil, err
	}
	r.codec = factory.CodecFor(chatcommon.OpenAIResponsesHostedToolCall)
	r.canonicalInput = arr(r.payload, "input")
	expanded, err := expandServerToolHistory(r.canonicalInput, r.active, r.codec)
	if err != nil {
		return nil, nil, err
	}
	r.payload.Set("input", expanded)
	return r, nil, nil
}

func hostedContainer(o *j.Object) bool {
	return hType(o) == "additional_tools" || hType(o) == "tool_search_output"
}
func clientCallable(o *j.Object) bool { return hType(o) == "function" || hType(o) == "custom" }
func clientCallableUsesName(name string, tools *j.Array) bool {
	for _, v := range tools.All() {
		o := hObj(v)
		if clientCallable(o) && o.Field("name") == name && o.Field("namespace") == j.Undefined {
			return true
		}
	}
	return false
}
func historicalClientCallableUsesName(name string, input *j.Array) bool {
	for _, v := range input.All() {
		o := hObj(v)
		if hostedContainer(o) && clientCallableUsesName(name, arr(o, "tools")) || isCallBatchItem(o) && o.Field("namespace") == j.Undefined && o.Field("name") == name {
			return true
		}
	}
	return false
}
func resolveServerToolName(base string, tools, input *j.Array, choice *j.Object) (string, error) {
	used := make(map[string]bool)
	collect := func(tools *j.Array) {
		for _, v := range tools.All() {
			t := hObj(v)
			if clientCallable(t) {
				used[str(t, "name")] = true
			}
			if hType(t) == "namespace" {
				for _, member := range arr(t, "tools").All() {
					if clientCallable(hObj(member)) {
						used[str(hObj(member), "name")] = true
					}
				}
			}
		}
	}
	collect(tools)
	for _, v := range input.All() {
		o := hObj(v)
		if hostedContainer(o) {
			collect(arr(o, "tools"))
		} else if isCallBatchItem(o) {
			used[str(o, "name")] = true
		}
	}
	for _, v := range toolSelectors(choice).All() {
		o := hObj(v)
		if clientCallable(o) && !(hType(o) == "function" && o.Field("name") == base && o.Field("namespace") == j.Undefined) {
			used[str(o, "name")] = true
		}
	}
	if !used[base] {
		return base, nil
	}
	for i := 2; i <= 1000; i++ {
		name := base + "_" + strconv.Itoa(i)
		if !used[name] {
			return name, nil
		}
	}
	return "", fmt.Errorf("Unable to resolve a free server tool function name for %s within 1000 attempts", base)
}
func rewriteToolsForHostedShim(tools *j.Array, t *hostedTool) (*j.Array, *j.Object) {
	var canonical *j.Object
	for _, v := range tools.All() {
		if t.matches(hObj(v)) {
			canonical = t.recognize(hObj(v))
		}
	}
	if canonical == nil {
		return tools, nil
	}
	out := j.NewArray()
	placed := false
	for _, v := range tools.All() {
		if !t.matches(hObj(v)) {
			out.Append(v)
		} else if !placed {
			out.Append(t.build(canonical, t.name))
			placed = true
		}
	}
	return out, canonical
}
func rewriteHostedDeclarations(payload *j.Object, t *hostedTool) (*j.Object, error) {
	out := payload.ShallowCopy()
	tools, canonical := rewriteToolsForHostedShim(arr(payload, "tools"), t)
	if canonical != nil {
		out.Set("tools", tools)
		t.canonical = canonical
	}
	input := arr(payload, "input")
	var next *j.Array
	for i, v := range input.All() {
		o := hObj(v)
		if !hostedContainer(o) {
			continue
		}
		updated, match := rewriteToolsForHostedShim(arr(o, "tools"), t)
		if match == nil {
			continue
		}
		if next == nil {
			next = input.ShallowCopy()
		}
		item := o.ShallowCopy()
		item.Set("tools", updated)
		next.Set(i, item)
	}
	if next != nil {
		out.Set("input", next)
	} else if canonical == nil {
		return nil, errors.New("Hosted server-tool registration did not match any request tool")
	}
	return out, nil
}
func toolSelectors(choice *j.Object) *j.Array {
	if hType(choice) == "allowed_tools" {
		return arr(choice, "tools")
	}
	return j.NewArray(choice)
}
func mapToolSelectors(choice *j.Object, f func(*j.Object) *j.Object) *j.Object {
	if hType(choice) != "allowed_tools" {
		return f(choice)
	}
	tools := arr(choice, "tools")
	var changed *j.Array
	for i, v := range tools.All() {
		o := hObj(v)
		if o == nil {
			continue
		}
		if n := f(o); n != o {
			if changed == nil {
				changed = tools.ShallowCopy()
			}
			changed.Set(i, n)
		}
	}
	if changed == nil {
		return choice
	}
	out := choice.ShallowCopy()
	out.Set("tools", changed)
	return out
}
func rewriteHostedToolChoice(value any, active []*hostedTool) any {
	choice := hObj(value)
	if choice == nil {
		return value
	}
	return mapToolSelectors(choice, func(o *j.Object) *j.Object {
		for _, t := range active {
			if t.dispatch == nil || !t.matches(o) {
				continue
			}
			n := j.NewObject()
			if hType(choice) == "allowed_tools" {
				if o.Field("namespace") != j.Undefined {
					return o
				}
				n = o.ShallowCopy()
			}
			n.Set("type", "function")
			n.Set("name", t.name)
			return n
		}
		return o
	})
}
func hostedToolChoiceToRestore(choice *j.Object, t *hostedTool) *j.Object {
	if t.matches(choice) {
		return choice
	}
	if hType(choice) == "allowed_tools" {
		for _, v := range toolSelectors(choice).All() {
			o := hObj(v)
			if o.Field("namespace") == j.Undefined && (t.matches(o) || choice.Field("mode") == "required" && hType(o) == "function" && o.Field("name") == t.name) {
				return choice
			}
		}
	}
	return nil
}
func isForcedServerToolChoice(value any, dispatchers map[string]*hostedTool) bool {
	if value == "required" {
		return true
	}
	choice := hObj(value)
	allowed := hType(choice) == "allowed_tools"
	if allowed && choice.Field("mode") != "required" {
		return false
	}
	for _, v := range toolSelectors(choice).All() {
		o := hObj(v)
		if hType(o) == "function" && (!allowed || o.Field("namespace") == j.Undefined) && dispatchers[str(o, "name")] != nil {
			return true
		}
	}
	return false
}
func restoreEchoedToolChoice(value any, active []*hostedTool) any {
	for _, t := range active {
		if t.originalChoice != nil {
			return t.originalChoice
		}
	}
	return value
}
func restoreEchoedTools(value any, active []*hostedTool) (any, error) {
	if value == j.Undefined {
		return value, nil
	}
	if value == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'map')")
	}
	tools := hArr(value)
	if tools == nil {
		return nil, j.TypeErrorf("tools.map is not a function")
	}
	out := tools.ShallowCopy()
	for i, v := range tools.All() {
		kind, err := jsProperty(v, "type")
		if err != nil {
			return nil, err
		}
		o := hObj(v)
		if kind == "function" && o.Field("namespace") == j.Undefined {
			for _, t := range active {
				if o.Field("name") == t.name && t.canonical != nil {
					out.Set(i, t.canonical)
					break
				}
			}
		}
	}
	return out, nil
}
func parseServerToolArguments(text string) *j.Object {
	if text == "" {
		return j.NewObject()
	}
	repaired, err := jsonrepair.Repair(text)
	if err != nil {
		return nil
	}
	value, _ := j.Parse(repaired)
	return hObj(value)
}

const serverToolReplayVersion = 1

func isCallBatchItem(o *j.Object) bool {
	return hType(o) == "function_call" || hType(o) == "custom_tool_call"
}
func isHostedToolCallPayload(o *j.Object) bool {
	version, _ := j.ReadSafeInteger(o.Field("v"))
	_, hasType := o.String("type")
	call := obj(o, "functionCall")
	if version != serverToolReplayVersion || !hasType || hType(call) != "function_call" {
		return false
	}
	for _, k := range []string{"call_id", "name", "arguments", "status"} {
		if _, ok := call.String(k); !ok {
			return false
		}
	}
	return true
}

type historyCall struct {
	replay    bool
	callID    string
	arguments any
	output    string
	feedback  *j.Object
}

func decodeHostedCarriers(turn []any, codec roundtrip.SidecarCodec) ([]*j.Object, []*j.Object, error) {
	decoded := make([]*j.Object, len(turn))
	errs := make([]error, len(turn))
	var wg sync.WaitGroup
	for i, v := range turn {
		o := hObj(v)
		text, ok := o.String("encrypted_content")
		if hType(o) != "reasoning" || !ok {
			continue
		}
		wg.Go(func() {
			value, found, err := codec.Decode(text)
			if err != nil {
				errs[i] = err
				return
			}
			if found {
				if !isHostedToolCallPayload(hObj(value)) {
					errs[i] = j.TypeErrorf("Invalid hosted-tool replay data")
					return
				}
				decoded[i] = hObj(value)
			}
		})
	}
	wg.Wait()
	var content, replays []*j.Object
	for i, v := range turn {
		if errs[i] != nil {
			return nil, nil, errs[i]
		}
		if decoded[i] != nil {
			replays = append(replays, decoded[i])
		} else {
			content = append(content, hObj(v))
		}
	}
	return content, replays, nil
}
func expandServerToolHistory(input *j.Array, active []*hostedTool, codec roundtrip.SidecarCodec) (*j.Array, error) {
	out := j.NewArray()
	for items := input.Items(); len(items) > 0; {
		if !wire.IsAssistantItem(hObj(items[0])) {
			out.Append(items[0])
			items = items[1:]
			continue
		}
		n := slices.IndexFunc(items, func(v any) bool { return !wire.IsAssistantItem(hObj(v)) })
		if n < 0 {
			n = len(items)
		}
		content, replays, err := decodeHostedCarriers(items[:n], codec)
		if err != nil {
			return nil, err
		}
		items = items[n:]
		var pending []any
		for _, item := range content {
			var replay *j.Object
			if len(replays) > 0 && hType(replays[0]) == hType(item) {
				replay, replays = replays[0], replays[1:]
			}
			idx := slices.IndexFunc(active, func(t *hostedTool) bool { return t.itemType == hType(item) })
			if idx < 0 {
				if !isCallBatchItem(item) {
					out.Append(pending...)
					pending = nil
				}
				out.Append(item)
				continue
			}
			t := active[idx]
			exp, err := t.expand(item, replay)
			if err != nil {
				return nil, err
			}
			call := obj(replay, "functionCall")
			if !exp.replay {
				call = j.NewObject(j.M("type", "function_call"), j.M("call_id", exp.callID), j.M("name", t.name), j.M("arguments", exp.arguments), j.M("status", "completed"))
			}
			out.Append(call)
			pending = append(pending, j.NewObject(j.M("type", "function_call_output"), j.M("call_id", call.Field("call_id")), j.M("output", exp.output)))
			if exp.feedback != nil {
				pending = append(pending, exp.feedback)
			}
		}
		out.Append(pending...)
	}
	return out, nil
}
