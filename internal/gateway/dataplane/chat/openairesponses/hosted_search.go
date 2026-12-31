package openairesponses

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	ws "github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/google/uuid"
)

const (
	searchShimToolName        = "web_search"
	maxDomainListEntries      = 100
	maxMalformedWireDumpChars = 1024
	iterationCap              = 30
)

var webSearchHostedTypes = wire.WebSearchToolTypes
var alphaSearchSettingKeys = []string{"user_location", "search_context_size", "filters", "image_settings", "allowed_callers", "external_web_access"}

func formatUserLocation(loc *j.Object) string {
	var parts []string
	for _, key := range []string{"city", "region", "country"} {
		if value := str(loc, key); value != "" && (key != "region" || value != str(loc, "city")) {
			parts = append(parts, value)
		}
	}
	result := strings.Join(parts, ", ")
	if timezone := str(loc, "timezone"); timezone != "" {
		if result != "" {
			result += " "
		}
		result += "(timezone: " + timezone + ")"
	}
	return result
}
func buildShimFunctionTool(canonical *j.Object, name string) *j.Object {
	tool := with(webSearchSchema, "name", name)
	parameters := obj(tool, "parameters").ShallowCopy()
	properties := obj(parameters, "properties").ShallowCopy()
	textEnabled := hostedSearchTypeEnabled(canonical, "text")
	imageEnabled := hostedSearchTypeEnabled(canonical, "image")
	if !textEnabled {
		properties.Delete("search_query")
	}
	if !imageEnabled {
		properties.Delete("image_query")
	}
	parameters.Set("properties", properties)
	tool.Set("parameters", parameters)
	mode := "text search"
	switch {
	case textEnabled && imageEnabled:
		mode = "text and image search"
	case imageEnabled:
		mode = "image search"
	}
	tool.Set("description", strings.Replace(str(tool, "description"), "text and image search", mode, 1))
	if location := formatUserLocation(obj(canonical, "user_location")); location != "" {
		tool.Set("description", str(tool, "description")+" Default user location: "+location+". Use this as the default when the user asks about local information without specifying a location.")
	}
	return tool
}
func hostedSearchTypeEnabled(tool *j.Object, kind string) bool {
	types := tool.Field("search_content_types")
	if nullish(types) {
		return kind == "text"
	}
	return slices.Contains(hArr(types).Items(), any(kind))
}

func isHostedWebSearchTool(o *j.Object) bool { return slices.Contains(webSearchHostedTypes, hType(o)) }
func recognizeWebSearchTool(o *j.Object) *j.Object {
	if !isHostedWebSearchTool(o) {
		return nil
	}
	n := o.ShallowCopy()
	if nullish(o.Field("search_context_size")) {
		n.Set("search_context_size", ws.DefaultSearchContextSize)
	}
	if nullish(o.Field("search_content_types")) {
		n.Set("search_content_types", j.NewArray("text"))
	}
	if nullish(o.Field("return_token_budget")) {
		n.Set("return_token_budget", "default")
	}
	return n
}
func alphaSearchSettingsFromHosted(tool *j.Object) *j.Object {
	out := j.NewObject()
	for _, key := range alphaSearchSettingKeys {
		out.Set(key, tool.Field(key))
	}
	return out
}
func extractFilters(tool *j.Object) (*j.Object, error) {
	result := j.NewObject()
	filters := obj(tool, "filters")
	for _, pair := range [][2]string{{"allowed_domains", "allowedDomains"}, {"blocked_domains", "blockedDomains"}} {
		if v := filters.Field(pair[0]); jsvalue.Truthy(v) {
			result.Set(pair[1], v)
		}
	}
	if jsvalue.Truthy(tool.Field("user_location")) {
		location := j.NewObject()
		for _, key := range []string{"city", "region", "country", "timezone"} {
			if v := obj(tool, "user_location").Field(key); !nullish(v) {
				location.Set(key, v)
			}
		}
		result.Set("userLocation", location)
	}
	if v := tool.Field("search_context_size"); !nullish(v) && !ws.IsSearchContextSize(v) {
		text, err := protocol.ToString(v)
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("Unvalidated web_search search_context_size '%s'", text)
	}
	result.Set("maxResults", j.Int(int64(ws.MaxResultsForContextSize(str(tool, "search_context_size")))))
	if kind := hType(tool); kind != "web_search_preview" && kind != "web_search_preview_2025_03_11" {
		switch tool.Field("external_web_access") {
		case false, "cached", "indexed":
			result.Set("indexOnly", true)
		}
	}
	image := obj(tool, "image_settings")
	result.Set("maxImageResults", image.Field("max_results"))
	result.Set("imageCaption", image.Field("caption"))
	return result, nil
}
func hostedTypeof(v any) string {
	switch v := v.(type) {
	case string:
		return "string"
	case j.Number:
		if v.IsRaw() {
			return "object"
		}
		return "number"
	case bool:
		return "boolean"
	}
	if v == nil {
		return "null"
	}
	if v == j.Undefined {
		return "undefined"
	}
	return "object"
}
func validateDomainListEntry(raw any) string {
	text, ok := raw.(string)
	if !ok {
		return "Expected string, got " + hostedTypeof(raw) + "."
	}
	clean := j.Trim(text)
	if clean != "" && !strings.ContainsAny(text, "/?#@:") && strings.IndexFunc(text, j.IsSpace) < 0 {
		if _, ok := ws.NormalizeDomainEntry(text); ok {
			return ""
		}
	}
	return "Invalid domain '" + text + "'"
}
func validateHostedEntry(tool *j.Object) *j.Object {
	invalid := func(message, param string) *j.Object { return hostedProblem(message, param, "invalid_request_error") }
	if v := tool.Field("search_context_size"); !nullish(v) && !ws.IsSearchContextSize(v) {
		return invalid("web_search tool search_context_size must be one of 'low' | 'medium' | 'high'; got "+protocol.JSONText(v)+".", "tools[].search_context_size")
	}
	if types := tool.Field("search_content_types"); !nullish(types) {
		items := hArr(types)
		if items.Len() == 0 || slices.ContainsFunc(items.Items(), func(v j.Value) bool { return v != "text" && v != "image" }) {
			return invalid("web_search search_content_types must contain text, image, or both.", "tools[].search_content_types")
		}
	}
	if settings := tool.Field("image_settings"); !nullish(settings) {
		image := hObj(settings)
		if image == nil {
			return invalid("web_search image_settings must be an object.", "tools[].image_settings")
		}
		if value := image.Field("max_results"); !nullish(value) {
			if n, ok := j.ReadSafeInteger(value); !ok || n <= 0 {
				return invalid("Image max_results must be a positive safe integer.", "tools[].image_settings.max_results")
			}
		}
		if value := image.Field("caption"); !nullish(value) {
			if _, ok := value.(bool); !ok {
				return invalid("Image caption must be a boolean.", "tools[].image_settings.caption")
			}
		}
	}
	filters := obj(tool, "filters")
	if v := tool.Field("filters"); !nullish(v) && filters == nil && !j.IsRawNumber(v) {
		kind := hostedTypeof(v)
		if hArr(v) != nil {
			kind = "array"
		}
		return invalid("web_search tool filters must be an object; got "+kind+".", "tools")
	}
	for _, key := range []string{"allowed_domains", "blocked_domains"} {
		v := filters.Field(key)
		if nullish(v) {
			continue
		}
		entries := hArr(v)
		if entries == nil {
			return invalid("web_search tool filters."+key+" must be an array of strings; got "+hostedTypeof(v)+".", "tools")
		}
		if entries.Len() > maxDomainListEntries {
			return invalid(fmt.Sprintf("web_search tool filters.%s accepts at most %d entries; got %d.", key, maxDomainListEntries, entries.Len()), "tools")
		}
		for _, e := range entries.All() {
			if message := validateDomainListEntry(e); message != "" {
				return invalid(message, "tools")
			}
		}
	}
	return nil
}
func prepareToolsForShim(entries []wire.ToolEntry) (raw, filters, problem *j.Object, err error) {
	for _, entry := range entries {
		tool := hObj(entry.Tool)
		if !isHostedWebSearchTool(tool) {
			continue
		}
		if problem = validateHostedEntry(tool); problem != nil {
			if strings.HasPrefix(entry.Path, "input[") {
				param := entry.Path
				if suffix, ok := strings.CutPrefix(str(problem, "param"), "tools[]"); ok {
					param += suffix
				}
				problem.Set("param", param)
			}
			return
		}
		raw = tool
		filters, err = extractFilters(raw)
		if err != nil {
			return
		}
	}
	return
}

func isWebSearchReplayIR(o *j.Object) bool {
	return o.Field("action") != j.Undefined && arr(o, "results") != nil
}
func synthesizeWebSearchCallID() string { return wire.GenerateItemID(wire.WebSearchCallItem) }
func synthesizeReplayCallID() string    { return gwruntime.ShortID("cc_replay") }
func actionToShimCallArgsJSON(action *j.Object, queryField string) any {
	var key string
	entries := j.NewArray()
	switch hType(action) {
	case "search":
		key = queryField
		for _, q := range ws.ActionSearchQueries(action) {
			entries.Append(j.NewObject(j.M("q", q)))
		}
	case "open_page":
		key = "open"
		url := action.Field("url")
		if nullish(url) {
			url = ""
		}
		entries.Append(j.NewObject(j.M("ref_id", url)))
	case "find_in_page":
		key = "find"
		entries.Append(j.NewObject(j.M("ref_id", action.Field("url")), j.M("pattern", action.Field("pattern"))))
	default:
		return j.Undefined
	}
	return protocol.JSONText(j.NewObject(j.M(key, entries)))
}
func expandWebSearchCall(item, replay *j.Object) (historyCall, error) {
	return expandWebSearchCallWithQuery(item, replay, "search_query")
}

func expandWebSearchCallWithQuery(item, replay *j.Object, queryField string) (historyCall, error) {
	if replay != nil {
		data := obj(replay, "data")
		if !isWebSearchReplayIR(data) {
			return historyCall{}, j.TypeErrorf("Invalid web search replay data")
		}
		if j.Equal(data.Field("action"), item.Field("action")) {
			if _, explicit := data.String("outputText"); !explicit && arr(data, "results").Len() == 0 {
				switch kind := hType(obj(data, "action")); kind {
				case "open_page", "find_in_page":
					return historyCall{}, j.TypeErrorf("Missing %s replay result", kind)
				}
			}
			return historyCall{replay: true, output: ws.RenderWebSearchCallOutput(data)}, nil
		}
	}
	call := historyCall{callID: synthesizeReplayCallID()}
	if item.Field("action") == nil {
		return historyCall{}, j.TypeErrorf("Cannot read properties of null (reading 'type')")
	}
	if item.Field("action") == j.Undefined {
		dump := ws.TruncatePreservingCodePoints(protocol.JSONText(item), maxMalformedWireDumpChars)
		call.arguments = "{}"
		call.output = "A prior web_search_call item in the conversation history was malformed (no `action` field). Original wire item: " + dump
	} else {
		call.arguments = actionToShimCallArgsJSON(obj(item, "action"), queryField)
		call.output = "Prior search results were not preserved in the conversation history. Call web_search again if you need them."
	}
	return call, nil
}

type searchResolution struct {
	ir      *j.Object
	failed  bool
	aborted error
}

func abortedResolution(ctx context.Context) searchResolution {
	return searchResolution{aborted: abortedStreamErrorFromSignal(ctx)}
}
func executionErrorIR(action *j.Object, message string) *j.Object {
	return j.NewObject(j.M("action", action), j.M("results", j.NewArray()), j.M("outputText", "Error: web_search failed: "+message))
}
func derivePlannedWebSearchAction(parsed ws.ParsedOperations, commands *j.Object) *j.Object {
	if len(parsed.Ops) > 0 {
		first := parsed.Ops[0]
		switch first.Kind {
		case "search", "image-search":
			var qs []string
			queries := j.NewArray()
			for _, op := range parsed.Ops {
				if op.Kind == "search" || op.Kind == "image-search" {
					qs = append(qs, op.Query)
					queries.Append(op.Query)
				}
			}
			return j.NewObject(j.M("type", "search"), j.M("query", strings.Join(qs, " | ")), j.M("queries", queries))
		case "open":
			out := j.NewObject(j.M("type", "open_page"))
			if first.URL != "" {
				out.Set("url", first.URL)
			}
			return out
		case "find":
			return j.NewObject(j.M("type", "find_in_page"), j.M("url", first.URL), j.M("pattern", first.Pattern))
		}
	}
	return j.NewObject(j.M("type", "search"), j.M("query", strings.Join(commands.Keys(), ", ")))
}
func parseAlphaUpstreamError(e *core.OperationError) error {
	if message, ok := obj(hostedErrorObject(e), "error").String("message"); ok {
		return errors.New(message)
	}
	return fmt.Errorf("OpenAI search upstream returned HTTP %d: %s", e.Head.Status, hostedErrorText(e))
}

type hostedSearch struct {
	id       string
	settings *j.Object
	raw      *j.Object
	results  bool
	session  *ws.Session
}

func (s *hostedSearch) executeAlphaSearchViaSubRequest(r *hostedRound, commands, action *j.Object) (*j.Object, error) {
	payload := j.NewObject(j.M("id", s.id), j.M("input", r.payload.Field("input")), j.M("commands", commands), j.M("settings", s.settings))
	result, err := r.runSubRequest(core.AlphaSearch, p.NewRecord(core.InboundHTTPHeaders.Of(nil), core.Payload.Of(payload)))
	if err != nil {
		return nil, err
	}
	if !result.OK() {
		e := core.OperationErrorOf(result)
		switch e.Kind {
		case core.FailureAborted:
			return nil, &protocol.StreamError{Kind: protocol.StreamAborted, Cause: e.Cause}
		case core.FailureTransport:
			return nil, e.Cause
		}
		return nil, parseAlphaUpstreamError(e)
	}
	body := result.Value.Body.(protocol.BufferedHTTPBody)
	if body.Kind != protocol.BodyJSON {
		return nil, errors.New("OpenAI search upstream returned a non-JSON success body")
	}
	output, ok := hObj(body.Value).String("output")
	if !ok {
		return nil, errors.New("OpenAI search upstream response must include an output string")
	}
	results := j.NewArray()
	if output != "" {
		results.Append(j.NewObject(j.M("type", "text_result"), j.M("url", ""), j.M("title", "OpenAI search output"), j.M("snippet", output)))
	}
	return j.NewObject(j.M("action", action), j.M("results", results), j.M("outputText", output)), nil
}
func hostedErrorMessage(e any) string {
	if err, ok := e.(error); ok {
		return err.Error()
	}
	return protocol.StringOf(e)
}
func settleSlot(r *hostedRound, action *j.Object, run func() (*j.Object, error)) func() searchResolution {
	var result searchResolution
	started, done := make(chan struct{}), make(chan struct{})
	r.workers.Go(func() {
		close(started)
		defer close(done)
		defer func() {
			if e := recover(); e != nil {
				result = searchResolution{failed: true, ir: executionErrorIR(action, hostedErrorMessage(e))}
			}
		}()
		if r.ctx.Err() != nil {
			result = abortedResolution(r.ctx)
			return
		}
		ir, err := run()
		var unsupported *ws.UnsupportedLocalWebSearchFeatureError
		var streamErr *protocol.StreamError
		switch {
		case r.ctx.Err() != nil:
			result = abortedResolution(r.ctx)
		case errors.As(err, &streamErr) && streamErr.Kind == protocol.StreamAborted:
			result.aborted = err
		case errors.As(err, &unsupported):
			result.ir = ws.UnsupportedLocalWebSearchFeatureIR(action, err.Error())
		case err != nil:
			result.failed = true
			result.ir = executionErrorIR(action, hostedErrorMessage(err))
		default:
			result.ir = ir
		}
	})
	<-started
	return func() searchResolution {
		<-done
		if r.ctx.Err() != nil {
			return abortedResolution(r.ctx)
		}
		return result
	}
}

// hostedCommandDiagnostic validates the local operation grouping before
// dispatch. Invalid singleton commands are projected from their attempted
// operation, not their argument-field name.
func hostedCommandDiagnostic(tool *j.Object, name string, ops []ws.Operation) *j.Object {
	image := hostedSearchTypeEnabled(tool, "image")
	if len(ops) == 0 {
		fields := "search_query[], open[], find[]"
		if image {
			fields = "search_query[], image_query[], open[], find[]"
		}
		return ws.SchemaErrorIR("malformed shim call arguments", "Malformed arguments", "Error: arguments must be a JSON object with sub-property arrays ("+fields+").")
	}
	for _, op := range ops {
		kind, field := "", ""
		switch op.Kind {
		case "search":
			kind, field = "text", "search_query"
		case "image-search":
			kind, field = "image", "image_query"
		case "wrong-type":
			switch op.SubProperty {
			case "search_query":
				kind, field = "text", "search_query"
			case "image_query":
				kind, field = "image", "image_query"
			}
		}
		if kind != "" && !hostedSearchTypeEnabled(tool, kind) {
			return ws.SchemaErrorIR(field, "Disabled search type", "Error: "+field+" is not enabled by search_content_types.")
		}
	}
	if len(ops) > 1 && slices.ContainsFunc(ops, func(op ws.Operation) bool {
		return (op.Kind != "search" && op.Kind != "image-search") || op.Error != ""
	}) {
		guidance := "Multiple `search_query` entries are fine (they collapse into one search). For `open`/`find`, or any mix of kinds, split into one call per `open[]` entry, `find[]` entry, or `search_query[]` batch."
		if slices.ContainsFunc(ops, func(op ws.Operation) bool {
			return op.Kind == "image-search" || op.Kind == "wrong-type" && op.SubProperty == "image_query"
		}) {
			guidance = "Batch search_query and image_query together. Send each open or find entry in a separate call."
		}
		return ws.SchemaErrorIR("ambiguous shim call", "Ambiguous tool call", "Error: ambiguous `"+name+"` tool call — each function_call maps to one web_search_call. "+guidance)
	}
	return nil
}

func (s *hostedSearch) planShimSlot(r *hostedRound, name string, commands *j.Object) *hostedSlot {
	parsed := ws.ParseWebSearchOperations(commands)
	action := derivePlannedWebSearchAction(parsed, commands)
	var supportErr error
	if r.iteration <= iterationCap && len(parsed.Ops) > 0 {
		supportErr = ws.AssertLocalWebSearchSupport(commands)
	}
	get := settleSlot(r, action, func() (*j.Object, error) {
		if r.iteration > iterationCap {
			return ws.SchemaErrorIR("tool budget exhausted", "Tool call budget exhausted", "Web search iteration limit (30) reached. Further web_search calls in this response will return this same error. Summarize what you have already learned, and continue the task using other available tools (shell, file inspection, prior knowledge) or directly answer based on what you've gathered."), nil
		}
		if len(parsed.Ops) == 0 {
			return hostedCommandDiagnostic(s.raw, name, parsed.Ops), nil
		}
		config, err := r.services.LocalWebSearch.LoadConfig(r.ctx)
		if err != nil {
			return nil, err
		}
		if config.PassthroughOpenAISearch.Enabled {
			return s.executeAlphaSearchViaSubRequest(r, commands, action)
		}
		if supportErr != nil {
			return ws.UnsupportedLocalWebSearchFeatureIR(derivePlannedWebSearchAction(ws.ParsedOperations{}, commands), supportErr.Error()), nil
		}
		if diagnostic := hostedCommandDiagnostic(s.raw, name, parsed.Ops); diagnostic != nil {
			return diagnostic, nil
		}
		session := *s.session
		if ws.IsSearchResponseLength(commands.Field("response_length")) {
			session.ResponseLength = str(commands, "response_length")
		}
		return session.ExecuteHostedCommands(r.ctx, parsed.Ops)
	})
	slot := &hostedSlot{id: synthesizeWebSearchCallID(), kind: "web_search_call", activity: "searching"}
	slot.run = func(func(*j.Object)) hostedOutcome {
		result := get()
		if result.aborted != nil {
			return hostedOutcome{aborted: result.aborted}
		}
		status := "completed"
		if result.failed {
			status = "failed"
		}
		item := j.NewObject(j.M("type", slot.kind), j.M("status", status), j.M("action", result.ir.Field("action")))
		public := result.ir.Field("publicResults")
		result.ir.Delete("publicResults")
		if s.results {
			if public == j.Undefined {
				public = result.ir.Field("results")
			}
			item.Set("results", public)
		}
		return hostedOutcome{item: item, data: result.ir, completedEvent: true}
	}
	return slot
}
func hasHostedHistory(payload *j.Object, kind string) bool {
	for _, v := range arr(payload, "input").All() {
		if hType(hObj(v)) == kind {
			return true
		}
	}
	return false
}
func webSearchHostedTool(ctx context.Context, r *hostedRequest, entries []wire.ToolEntry) (*hostedTool, *j.Object, error) {
	raw, filters, problem, err := prepareToolsForShim(entries)
	if err != nil || problem != nil {
		return nil, problem, err
	}
	if raw == nil && !hasHostedHistory(r.payload, "web_search_call") {
		return nil, nil, nil
	}
	service := r.services.LocalWebSearch
	include := arr(r.payload, "include").Items()
	search := &hostedSearch{id: uuid.NewString(), settings: alphaSearchSettingsFromHosted(raw), raw: raw, results: slices.Contains(include, any("web_search_call.results"))}
	search.session = service.CreateSession(ws.SessionOptions{APIKeyID: r.services.Auth.APIKey.ID, Filters: filters, IncludeSearchActionSources: slices.Contains(include, any("web_search_call.action.sources"))})
	tool := &hostedTool{base: searchShimToolName, matches: isHostedWebSearchTool, recognize: recognizeWebSearchTool, build: buildShimFunctionTool, itemType: "web_search_call", expand: expandWebSearchCall}
	if raw != nil && !hostedSearchTypeEnabled(raw, "text") && hostedSearchTypeEnabled(raw, "image") {
		tool.expand = func(item, replay *j.Object) (historyCall, error) {
			return expandWebSearchCallWithQuery(item, replay, "image_query")
		}
	}
	if raw != nil {
		tool.dispatch = func(round *hostedRound, commands *j.Object) (*hostedSlot, error) {
			if commands == nil {
				commands = j.NewObject()
			}
			return search.planShimSlot(round, tool.name, commands), nil
		}
	}
	return tool, nil, nil
}
