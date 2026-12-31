package openairesponses

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/upstreammeta"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestMain(m *testing.M) {
	if _, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom"}, {Kind: "chatgpt"}}); err != nil {
		panic(err)
	}
	m.Run()
}
func asObj(v any) *j.Object { o, _ := v.(*j.Object); return o }
func asString(v any) string { s, _ := v.(string); return s }
func integer(v any) int64   { n, _ := j.ReadSafeInteger(v); return n }
func optionalString(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}
func vectorError(err error) *j.Object {
	e := tv.ErrorOf(err)
	return j.NewObject(j.M("name", e.Name), j.M("message", e.Message))
}
func operationFailure(o *j.Object) *core.OperationError {
	head := obj(o, "head")
	if head == nil {
		head = o
	}
	b := obj(o, "body")
	bs, _ := b.Field("bytes").([]byte)
	return &core.OperationError{Kind: core.FailureKind(str(o, "kind")), Head: &core.ResponseHead{Status: int(integer(head.Field("status"))), Headers: coretest.Headers(head.Field("headers"))}, Protocol: o.Field("error"), Body: protocol.BufferedHTTPBody{Kind: protocol.BodyKind(str(b, "kind")), Text: str(b, "text"), Bytes: bs, Value: b.Field("value")}}
}
func streamError(o *j.Object) error {
	reason := func(o *j.Object) error {
		if e, ok := o.Object("reason"); ok {
			return errors.New(str(e, "$e"))
		}
		return nil
	}
	e := &protocol.StreamError{Kind: protocol.StreamErrorKind(str(o, "kind")), Message: str(o, "message"), Cause: reason(o)}
	if e.Kind == protocol.StreamTransport {
		inner := obj(o, "error")
		cause := reason(inner)
		if inner.Field("kind") == "transport" {
			cause = errors.New(str(obj(inner, "error"), "$e"))
		}
		e.Cause = &core.TransportFailure{Kind: core.FailureKind(str(inner, "kind")), Cause: cause}
	}
	return e
}
func TestResponseVectors(t *testing.T) {
	files, err := filepath.Glob("testdata/vectors/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".json")
		if strings.HasPrefix(name, "scenario-") || strings.HasPrefix(name, "web-search-") || name == "image-generation-tool" {
			continue
		}
		tv.RunFile(t, file, tv.Options{}, func(c *tv.Case) { got, err := pureVector(name, c); c.Check(got, err) })
	}
}

var shapeCases = map[string]func(*j.Object, *j.Object) *j.Object{
	"applyOpenAIResponsesRoleCompatibility":              roleCompatibility,
	"forceOpenAIResponsesStoreFalse":                     forceStoreFalse,
	"normalizeOpenAIResponsesEmptyToolsToolChoice":       emptyToolsChoice,
	"stripOpenAIResponsesPromptCacheKey":                 stripPromptCacheKey,
	"applyOpenAIResponsesModelCompatibility":             applyModelCompatibility,
	"normalizeOpenAIResponsesVendorQwen":                 normalizeQwen,
	"nullOpenAIResponsesUnresolvedFunctionCallNamespace": nullUnresolvedNamespace,
}

func pureVector(name string, c *tv.Case) (any, error) {
	args := c.Args()
	arg := func(i int) any {
		if i >= len(args) {
			return j.Undefined
		}
		return args[i]
	}
	a, b, z := arg(0), arg(1), arg(2)
	x, y := asObj(a), asObj(b)
	list, _ := a.(*j.Array)
	same := func(v any) (any, error) {
		if v == a {
			return "unchanged", nil
		}
		return v, nil
	}
	if shape := shapeCases[name]; shape != nil {
		return same(shape(x, y))
	}
	now := time.UnixMilli(1800000000999)
	sources := resourceSources{obj(y, "request"), integer(y.Field("createdAt")), y.Field("stored") == true}
	switch name {
	case "normalizeAssistantInputText":
		normalized, err := normalizeAssistantInputText(list)
		if err != nil {
			return nil, err
		}
		return same(normalized)
	case "openaiResponsesItemId":
		if id := itemID(x); id != "" {
			return id, nil
		}
		return nil, nil
	case "openaiResponsesTargetPicker":
		model := j.NewObject(j.M("endpoints", x))
		target, err := TargetPicker.Pick(model)
		var value any = string(target)
		if err != nil {
			value = vectorError(err)
		}
		return j.NewArray(TargetPicker.CanServe(model), value), nil
	case "readChatGPTSupportsDisabledReasoning":
		v, err := upstreammeta.ReadChatGPTSupportsDisabledReasoning(asString(a), b)
		if v == nil {
			return j.Undefined, err
		}
		return *v, nil
	case "modelSupportsNativePersistent":
		return nativePersistent(asString(a), y)
	case "remapPersistentReasoningEffort":
		out, err := remapPersistent(x, asString(b), asObj(z))
		if err != nil {
			return nil, err
		}
		return same(out)
	case "billableUsageFromOpenAIResponsesResult":
		return billableUsage(x)
	case "sumOpenAIResponsesUsage":
		out, err := SumUsage(x, y)
		if out == nil && err == nil {
			return j.Undefined, nil
		}
		return out, err
	case "rewriteOpenAIResponsesInboundUsageEvent":
		return rewriteUsage(x, b == true, asString(z), "auto")
	case "completeUsage":
		return completeUsage(x), nil
	case "completeResponseResource":
		return completeResource(x, sources, z == true, now)
	case "completeOpenAIResponsesEventResource":
		return completeEvent(x, sources, now)
	case "extractResponseResourceRequestDefaults":
		return extractDefaults(context.Background(), x, &hostedMock{files: y, trace: func(*j.Array) {}})
	case "openaiResponsesInputErrorBody":
		return inputErrorBody(x), nil
	case "openaiResponsesInputError":
		return operationValue(InputError(x)), nil
	case "openaiResponsesMissingModelError":
		return operationValue(missingModelError(asString(a))), nil
	case "openaiResponsesUnsupportedModelError":
		return operationValue(unsupportedModelError(asString(a))), nil
	case "openaiResponsesRoutingUnavailableError":
		return operationValue(routingUnavailableError(asString(a))), nil
	case "wrapNonJsonOpenAIResponsesError":
		return wrapNonJSON(asString(a), int(integer(b))), nil
	case "operationErrorToOpenAIResponsesErrorEvent":
		return operationErrorEvent(operationFailure(x)), nil
	case "openaiResponsesStreamErrorMessage":
		return StreamErrorMessage(streamError(x)), nil
	case "parseOpenAIResponsesJsonBody":
		id, payload, failure := parseJSONBody(testbody.RequestBody(x))
		if failure != nil {
			return j.NewObject(j.M("ok", false), j.M("error", failure)), nil
		}
		return j.NewObject(j.M("ok", true), j.M("modelId", id), j.M("payload", payload)), nil
	case "containsCompactionTrigger":
		return hasTrigger(list), nil
	case "isOpenAIResponsesCompactShimItem":
		return isShimItem(x), nil
	case "expandShimCompactionItems":
		return same(expandShimItems(x))
	case "completeOpenAIResponsesCompaction":
		return completeCompaction(x, integer(b))
	case "runSimulatedCompaction":
		return simulatedVector(list)
	case "rewriteCollaborationShimPayload":
		plan, err := rewriteCollaboration(x, y)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return j.NewObject(j.M("kind", "unchanged")), nil
		}
		if plan.failure != nil {
			return j.NewObject(j.M("kind", "error"), j.M("error", operationValue(*plan.failure))), nil
		}
		set := &tv.Set{}
		for _, n := range plan.names {
			set.Items = append(set.Items, n)
		}
		return j.NewObject(j.M("kind", "rewritten"), j.M("payload", plan.payload), j.M("targetNamespace", plan.target), j.M("names", set)), nil
	case "createClientEventRestorer":
		var names []string
		for _, v := range z.(*j.Array).All() {
			names = append(names, asString(v))
		}
		r := newClientRestorer(asString(b), names)
		out := j.NewArray()
		for _, v := range list.All() {
			e, err := r.restore(asObj(v))
			if err != nil {
				out.Append(j.NewObject(j.M("error", vectorError(err))))
				break
			}
			if e == v {
				out.Append("same")
			} else {
				out.Append(e)
			}
		}
		return out, nil
	case "serializeWsJson":
		return serializeWS(a, optionalString(b))
	case "normalizeErrorBody":
		return normalizeErrorBody(a, int(integer(b))), nil
	case "parseInterruptControlMessage":
		if o := parseInterrupt(asString(a)); o != nil {
			return o, nil
		}
		return j.Undefined, nil
	case "errorPayloadFromOperationError":
		return operationErrorPayload(operationFailure(x)), nil
	case "parseWebSocketCreateFrame":
		f := parseCreateFrame(asString(a))
		out := j.NewObject(j.M("ok", f.failure == nil))
		if f.eventID != nil {
			out.Set("eventId", *f.eventID)
		}
		if f.failure != nil {
			out.Set("status", j.Int(400))
			out.Set("error", f.failure)
		} else {
			out.Set("modelId", f.model)
			out.Set("payload", f.payload)
		}
		return out, nil
	case "buildWsErrorFrame":
		return wsErrorFrame(int(integer(a)), y, optionalString(z)), nil
	case "createDownstreamSequence":
		var seq sequence
		out := j.NewArray()
		for _, v := range list.All() {
			if v == "take" {
				out.Append(seq.take())
			} else {
				out.Append(seq.renumber(asObj(v)))
			}
		}
		return out, nil
	case "describeOpenAIResponsesSessionError":
		prev := x.Field("kind") == "previous_response_not_found"
		id := str(x, "itemId")
		if prev {
			id = str(x, "previousResponseId")
		}
		failure := describeSessionError(prev, id)
		return j.NewObject(j.M("status", j.Int(int64(failure.status))), j.M("error", failure.details)), nil
	case "httpSessionWritesState":
		return httpSessionWritesState(integer(a), b), nil
	case "websocket-session-memory":
		return memoryVector(c.Context(), list)
	}
	return nil, errors.New("unknown vector " + name)
}
func simulatedVector(texts *j.Array) (any, error) {
	calls := j.NewArray()
	var warned *j.Array
	original := j.NewObject(j.M("input", j.NewArray(j.NewObject(j.M("type", "message"), j.M("role", "user"), j.M("content", "user")))), j.M("tools", j.NewArray()))
	turn, err := simulatedCompaction(original, func(body *j.Object) (compactTurn, error) {
		calls.Append(body)
		n := int64(calls.Len())
		u := j.NewObject(j.M("input_tokens", j.Int(n)), j.M("output_tokens", j.Int(n)), j.M("total_tokens", j.Int(2*n)))
		r := j.NewObject(j.M("id", "r"), j.M("object", "response"), j.M("model", "m"), j.M("status", "completed"), j.M("output", j.NewArray()), j.M("error", nil), j.M("incomplete_details", nil), j.M("usage", u))
		return compactTurn{record: p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200 + int(n)}, r))), result: r, text: asString(texts.At(int(n - 1)))}, nil
	}, func(s string) {
		if warned == nil {
			warned = j.NewArray()
		}
		warned.Append(s)
	})
	if err != nil {
		return nil, err
	}
	turn.result.Set("id", "resp_compact_shim_<uuid>")
	asObj(arr(turn.result, "output").At(0)).Set("id", "cmp_<hex>")
	result := j.NewObject(j.M("kind", "ok"), j.M("head", coretest.Value(core.Response.Get(turn.record).Value.Head)), j.M("result", turn.result))
	return j.NewObject(j.M("calls", calls), j.M("warned", warned), j.M("result", result)), nil
}
func memoryVector(ctx context.Context, steps *j.Array) (any, error) {
	h, err := repo.NewOpenAIResponsesContentHasher(strings.Repeat("ab", 32))
	if err != nil {
		return nil, err
	}
	memory := newSessionMemory()
	stores := map[string]*stateStore{}
	now := time.Now()
	out := j.NewArray()
	for _, v := range steps.All() {
		a := v.(*j.Array)
		op, key := asString(a.At(0)), asString(a.At(1))
		var id string
		if a.Len() > 2 {
			id = asString(a.At(2))
		}
		s := stores[key]
		if s == nil {
			apiKey, _, _ := strings.Cut(key, ":")
			s = newStateStore(apiKey, h, memory, nil, nil)
			s.now = func() time.Time { return now }
			stores[key] = s
		}
		var result any
		var err error
		switch op {
		case "now":
			now = time.UnixMilli(integer(a.At(1)))
		case "evict":
			memory.evictSnapshot(key, id)
		case "persist":
			result, err = s.persistOutputItem(ctx, asObj(a.At(2)))
		case "item":
			result = s.getItemByID(id)
		case "loadInput":
			items := a.At(2).(*j.Array)
			err = s.loadInputItems(ctx, items, items)
		case "stage":
			err = s.stageInputItems(a.At(2).(*j.Array))
		case "load":
			var row *snapshot
			row, err = s.loadSnapshot(ctx, id)
			if row != nil {
				ids := j.NewArray()
				for _, k := range row.ItemIDStrings() {
					if strings.HasPrefix(k, "stored_") {
						k = "stored_*"
					}
					ids.Append(k)
				}
				result = j.NewObject(j.M("id", row.ID), j.M("apiKeyId", row.APIKeyID), j.M("itemIds", ids), j.M("refreshedAt", j.Float(row.RefreshedAt)))
			}
		case "commit":
			var ids []string
			for _, v := range a.At(4).(*j.Array).All() {
				ids = append(ids, asString(v))
			}
			err = s.commitSnapshot(ctx, id, a.At(3) == "replace", ids)
		}
		if err != nil {
			result = j.NewObject(j.M("error", vectorError(err)))
		}
		out.Append(result)
	}
	return out, nil
}

func operationValue(result core.OperationResult) *j.Object {
	e := core.OperationErrorOf(result)
	return j.NewObject(j.M("ok", false), j.M("error", j.NewObject(j.M("kind", string(e.Kind)), j.M("head", coretest.Value(*e.Head)), j.M("error", e.Protocol))))
}
