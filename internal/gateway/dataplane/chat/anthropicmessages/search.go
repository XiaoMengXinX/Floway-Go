package anthropicmessages

import (
	"context"
	"errors"
	"fmt"
	"strings"

	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const searchName = "web_search"

var searchTool = j.NewObject(
	j.M("name", searchName),
	j.M("description", "The web_search tool searches the internet and returns up-to-date information from web sources."),
	j.M("input_schema", j.NewObject(j.M("type", "object"), j.M("properties", j.NewObject(j.M("query", j.NewObject(j.M("type", "string"), j.M("description", "Search query"))))), j.M("required", j.NewArray("query")))),
)

type searchState struct {
	mode, version string
	remainingUses *int64
	filters       *j.Object
	ownership     []string
}

func nativeTool(t *j.Object) bool {
	switch t.Field("type") {
	case "web_search_20250305", "web_search_20260209", "web_search_20260318":
		return true
	default:
		return false
	}
}

func validateTools(tools *j.Array) (searchState, string) {
	var native *j.Object
	var state searchState
	index := 0
	clash := false
	for i, v := range tools.Items() {
		t := object(v)
		if nativeTool(t) {
			if native != nil {
				return searchState{}, "Only one native web search tool definition is supported per request."
			}
			native, index = t, i
		} else if t.Field("name") == searchName {
			clash = true
		}
	}
	if native == nil {
		return state, ""
	}
	state.version = str(native, "type")
	path := fmt.Sprintf("tools.%d.%s", index, state.version)
	if native.Has("name") && native.Field("name") != searchName {
		return searchState{}, path + ".name: Input should be 'web_search'"
	}
	if clash {
		return searchState{}, "Native web search tool name collides with another client tool: web_search."
	}
	if present(native.Field("allowed_domains")) && present(native.Field("blocked_domains")) {
		return searchState{}, path + ": Specify only one of allowed_domains and blocked_domains."
	}
	state.filters = j.NewObject()
	for _, pair := range [][2]string{{"allowed_domains", "allowedDomains"}, {"blocked_domains", "blockedDomains"}} {
		value := native.Field(pair[0])
		if !present(value) {
			continue
		}
		list, ok := domains(value)
		if !ok {
			return searchState{}, path + "." + pair[0] + ": Expected a list of domains with optional paths."
		}
		if list.Len() == 0 {
			return searchState{}, path + "." + pair[0] + ": Empty list of domains is ambiguous. Provide at least one domain or null."
		}
		state.filters.Set(pair[1], list)
	}
	if value := native.Field("max_uses"); present(value) {
		n, ok := j.ReadSafeInteger(value)
		if !ok || n < 0 {
			return searchState{}, path + ".max_uses: Expected a non-negative safe integer."
		}
		state.remainingUses = &n
	}
	if loc := child(native, "user_location"); loc != nil {
		out := j.NewObject()
		for _, k := range []string{"city", "region", "country", "timezone"} {
			if v := loc.Field(k); present(v) {
				out.Set(k, v)
			}
		}
		state.filters.Set("userLocation", out)
	}
	return state, ""
}

func domains(value any) (*j.Array, bool) {
	a, ok := value.(*j.Array)
	if !ok {
		return nil, false
	}
	out := j.NewArray()
	seen := map[string]bool{}
	for _, v := range a.Items() {
		raw, ok := v.(string)
		if !ok {
			return nil, false
		}
		d := j.Trim(raw)
		if strings.IndexFunc(d, j.IsSpace) >= 0 || strings.ContainsAny(d, "\\?#") {
			return nil, false
		}
		host, _, _ := strings.Cut(d, "/")
		if _, valid := websearch.NormalizeDomainEntry(host); !valid {
			return nil, false
		}
		if !seen[d] {
			seen[d] = true
			out.Append(d)
		}
	}
	return out, true
}

func newSearchState(s searchState, choice *j.Object, messages *j.Array) searchState {
	if s.version == "" {
		if hasOwnedMarkers(messages) {
			return searchState{mode: "replay_only"}
		}
		return searchState{mode: "inactive"}
	}
	if choice.Field("type") == "none" || (choice.Field("type") == "tool" && choice.Field("name") != searchName) {
		return searchState{mode: "excluded"}
	}
	s.mode = "active"
	return s
}

func prepareSearch(o *j.Object) (*j.Object, searchState, string, error) {
	tools, _ := o.Array("tools")
	if tools == nil && present(o.Field("tools")) {
		return nil, searchState{}, "", j.TypeErrorf("(payload.tools ?? []).flatMap is not a function")
	}
	for _, v := range tools.Items() {
		if v == nil {
			return nil, searchState{}, "", j.TypeErrorf("Cannot read properties of null (reading 'type')")
		}
	}
	state, msg := validateTools(tools)
	if msg != "" {
		return nil, searchState{}, msg, nil
	}
	messages, ok := o.Array("messages")
	if !ok {
		if _, iterable := o.Field("messages").(string); iterable {
			return nil, searchState{}, "", j.TypeErrorf("messages.some is not a function")
		}
		return nil, searchState{}, "", j.TypeErrorf("messages is not iterable")
	}
	if err := validateReplay(messages); err != nil {
		return nil, searchState{}, "", err
	}
	state = newSearchState(state, child(o, "tool_choice"), messages)
	if state.mode == "inactive" {
		return o, state, "", nil
	}
	out := o.ShallowCopy()
	if tools != nil {
		updated := tools.ShallowCopy()
		for i, v := range tools.Items() {
			if nativeTool(object(v)) {
				updated.Set(i, searchTool)
			}
		}
		out.Set("tools", updated)
	}
	out.Set("messages", state.replay(messages))
	return out, state, "", nil
}

func invalidSearch(msg string) core.OperationResult {
	return common.ProtocolError(400, errorEvent(invalidRequest, msg, nil), nil)
}

func shouldShim(api core.ProtocolOp, opts *j.Object) bool {
	return api != generate || opts.Field("anthropicMessagesWebSearch") == "shim"
}

type searchService interface {
	ResolveBackend(context.Context) (*websearch.ConfiguredBackend, error)
	Search(context.Context, *websearch.ConfiguredBackend, string, *j.Object) (*j.Object, error)
}

type searchProvider func(*common.GatewayServices) searchService

func localSearch(s *common.GatewayServices) searchService { return s.LocalWebSearch }

type searchFunc func(context.Context, *j.Object) (websearch.SearchOutcome, error)

func searchStage(op core.ProtocolOp, picker chat.TargetPicker, provider searchProvider) *p.Step {
	def := p.StepDef{
		Name:         "gateway:anthropic-messages:shim-web-search",
		Request:      p.Edge{Needs: p.Spec{core.RequestModel.Required(), core.Payload.Required()}, Provides: p.Spec{core.Payload.Required()}},
		ShortCircuit: common.GatewayCoreResponse, Response: responseEdge}
	if op == count {
		def.Name = "gateway:anthropic-messages-count-tokens:prepare-web-search"
		def.Request.Needs = def.Request.Needs.With(core.Upstream.Required())
		def.Response = p.Edge{}
	}
	def.Execute = func(ctx context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
		model := core.RequestModel.Get(req)
		var api core.ProtocolOp
		if op == count {
			api = chat.PickTokenCountTarget(core.Upstream.Get(req).Kind, model, generate)
		} else {
			var err error
			api, err = picker.Pick(model)
			if err != nil {
				return p.Record{}, err
			}
		}
		if !shouldShim(api, child(model, "options")) {
			return s.Next(req).Wait()
		}
		payload, state, msg, err := prepareSearch(core.ObjectPayload.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		if msg != "" {
			return p.NewRecord(core.Response.Of(invalidSearch(msg))), nil
		}
		if state.mode == "inactive" {
			return s.Next(req).Wait()
		}
		req = req.With(core.ObjectPayload.Of(payload))
		if op == count {
			return s.Next(req).Wait()
		}
		var search searchFunc
		if state.mode == "active" {
			services := p.ServicesOf[*common.GatewayServices](s)
			service := provider(services)
			backend, err := service.ResolveBackend(ctx)
			if err != nil {
				return p.Record{}, err
			}
			if backend.Type != "enabled" {
				msg := "Native Anthropic Messages web search requires an enabled search backend."
				if backend.Type == "missing-credential" {
					msg = fmt.Sprintf("Native Anthropic Messages web search is missing the configured %s credential.", backend.Backend)
				}
				return p.NewRecord(core.Response.Of(common.ProtocolError(500, internalPayload(shared.ToInternalDebugError(errors.New(msg))), nil))), nil
			}
			var session *websearch.Session
			if real, ok := service.(*websearch.Service); ok {
				session = real.CreateSession(websearch.SessionOptions{APIKeyID: services.Auth.APIKey.ID})
			}
			search = func(ctx context.Context, q *j.Object) (websearch.SearchOutcome, error) {
				op := websearch.SearchOperation{ID: 0, Kind: "search", Query: str(q, "query")}
				request := websearch.SearchRequestIR{Operations: []websearch.SearchOperation{op}, Filters: state.filters}
				if session != nil {
					result, err := session.Execute(ctx, request)
					if err != nil {
						return websearch.SearchOutcome{}, err
					}
					return result.Require(0, 0)
				}
				if websearch.SearchQuerySkipped(op, request) {
					return websearch.SearchOutcome{OperationID: 0, Kind: "search", Status: websearch.SearchSkipped}, nil
				}
				raw, err := service.Search(ctx, backend, services.Auth.APIKey.ID, q)
				if err != nil {
					return websearch.SearchOutcome{}, err
				}
				return websearch.QueryOutcomeFromBackend(op, raw), nil
			}
		}
		return wrapResponse(s.Next(req), func(stream chat.EventStream) (chat.EventStream, error) {
			return rewriteSearchStream(&s.StageScope, stream, state, search)
		})
	}
	return p.MustStep(def)
}
