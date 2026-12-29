package anthropicmessages

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestFunctions(t *testing.T) {
	for _, name := range []string{"parse-http", "shape", "cache-ttl", "errors", "usage", "web-search", "affinity"} {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", vectorOptions, functionVector)
	}
}

func number(o *j.Object, k string) int { n, _ := j.ReadSafeInteger(o.Field(k)); return int(n) }
func stringsOf(a *j.Array) []string {
	out := make([]string, a.Len())
	for i, v := range a.Items() {
		out[i] = v.(string)
	}
	return out
}

func stringPtr(o *j.Object, k string) *string {
	if s, ok := o.String(k); ok {
		return &s
	}
	return nil
}

func operationFailure(o *j.Object) *core.OperationError {
	e := &core.OperationError{Kind: core.FailureKind(str(o, "kind")), Protocol: o.Field("error")}
	if h := child(o, "head"); h != nil {
		e.Head = &core.ResponseHead{Status: number(h, "status"), Headers: coretest.Headers(h.Field("headers"))}
	}
	if b := child(o, "body"); b != nil {
		bytes, _ := b.Field("bytes").([]byte)
		e.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyKind(str(b, "kind")), Value: b.Field("value"), Text: str(b, "text"), Bytes: bytes}
	}
	return e
}

func searchValue(s searchState) *j.Object {
	out := fields("mode", s.mode)
	if s.mode == "inactive" {
		return out
	}
	if s.mode == "active" {
		out.Set("toolVersion", s.version)
		if s.maxUses != nil {
			out.Set("maxUses", j.Int(*s.maxUses))
		}
		out.Assign(s.filters)
	}
	out.Set("priorSearchUseCount", j.Int(s.prior))
	out.Set("requestSearchResultOwnership", testvec.Normalize(s.ownership))
	return out
}

func functionVector(c *testvec.Case) {
	if c.Raw.Has("affinity") {
		affinityVector(c)
		return
	}
	a, b, d := c.Arg(0), c.Arg(1), c.Arg(2)
	o := object(a)
	symbol := str(c.Raw, "symbol")
	var got any
	var err error
	switch symbol {
	case "parseAnthropicMessagesHttpBody":
		r, bad, e := parseBody(testbody.RequestBody(o), coretest.Headers(b))
		check(c, e)
		if bad != nil {
			got = fields("ok", false, "status", j.Int(400), "body", bad)
		} else {
			got = fields("ok", true, "modelId", r.model, "stream", r.stream, "headers", coretest.Value(r.headers), "payload", r.payload, "anthropicBeta", testvec.Normalize(r.beta))
		}
	case "stripBillingAttributionFromPayload", "overrideAnthropicMessagesCacheTtl":
		flags := stringsOf(array(b))
		var payload *j.Object
		if symbol == "stripBillingAttributionFromPayload" {
			payload, flags, err = stripBilling(o, flags, object(d))
		} else {
			payload, flags, err = overrideCacheTTL(o, flags, d.(string))
		}
		got = fields("payload", payload, "anthropicBeta", testvec.Normalize(flags))
	case "applyAnthropicRoleCompatibility":
		got, err = applyRoles(o, object(b))
	case "normalizeEmptyToolsToolChoice":
		got = normalizeEmptyTools(o, object(b))
	case "anthropicMessagesErrorHttpStatus":
		got = errorStatus(o)
	case "anthropicMessagesErrorBody":
		got = errorBody(a.(string), b.(string), object(d))
	case "anthropicMessagesGatewayError":
		got = gatewayError(testvec.IntArg(c, 0), b.(string), d.(string), object(c.Arg(3)))
	case "anthropicMessagesInputError":
		got = inputError(&translation.InputError{Message: str(o, "message"), Param: stringPtr(o, "param"), Code: stringPtr(o, "code")})
	case "anthropicMessagesMissingModelError":
		got = missingModel(a.(string))
	case "anthropicMessagesUnsupportedModelError":
		got = unsupportedModel(a.(string))(b.(string))
	case "anthropicMessagesRoutingUnavailableError":
		got = routingUnavailable(a.(string))
	case "internalAnthropicMessagesErrorPayload":
		got = internalPayload(o)
	case "wrapNonJsonAnthropicMessagesError":
		got = wrapNonJSON(a.(string), testvec.IntArg(c, 1))
	case "operationErrorToAnthropicMessagesErrorEvent":
		got = operationErrorEvent(operationFailure(o))
	case "renderAnthropicMessagesHostError":
		f := child(o, "failure")
		r := renderHostError(common.HostError{Failure: &gwruntime.AuthFailure{Status: number(f, "status"), Message: str(f, "message"), Reason: str(f, "reason")}})
		res := common.InboundHTTPResponseKey.Get(r)
		got = fields("inbound.http.response", fields("head", coretest.Value(res.Head), "body", coretest.Value(res.Body)))
	case "anthropicMessagesUsageOptions.createStreamAccumulator":
		got, err = usageVector(c, o)
	case "createAnthropicMessagesStreamCompletenessTracker":
		tracker := newTracker()
		for _, v := range array(a).Items() {
			tracker.Observe(object(v))
		}
		got = tracker.IsComplete()
	case "prepareAnthropicMessagesWebSearchShimRequest":
		payload, state, msg, prepareErr := prepareSearch(o)
		err = prepareErr
		if msg != "" {
			got = fields("type", "invalid-request", "message", msg)
		} else {
			got = fields("type", "ok", "payload", payload, "state", searchValue(state))
		}
	case "shouldRunWebSearchShim":
		got = shouldShim(core.ProtocolOp(a.(string)), object(b))
	case "buildWebSearchInvalidRequestError":
		got = invalidSearch(a.(string))
	case "encodeWebSearchResultPayload", "encodeWebSearchCitationPayload":
		got, err = encodeSearchPayload(o)
	default:
		c.Fatal(symbol)
	}
	if err == nil {
		if r, ok := got.(*j.Object); ok {
			if (r == o) != (c.Raw.Field("same") == true) {
				c.Error("result identity mismatch")
			}
			if r.Has("payload") && (child(r, "payload") == o) != (c.Raw.Field("samePayload") == true) {
				c.Error("payload identity mismatch")
			}
		}
		if _, ok := got.(core.OperationResult); ok {
			got = coretest.Value(got)
		}
		if r, ok := got.(*j.Object); ok {
			got = normalizeGolden(c, r, nil)
		}
	}
	c.Check(testvec.AnyOrder(got), err)
}

func TestLazyMessagesParse(t *testing.T) {
	text := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "prompt", Encoding: j.BlobUTF8, RawByteLength: 3, TextByteLength: 3, JSONEscapedByteLength: 3}))
	messages := j.NewArray(j.NewObject(j.M("role", "user"), j.M("content", text)))
	input := j.NewObject(j.M("model", "m"), j.M("system", text), j.M("messages", messages))
	parsed, bad, err := parseBody(common.HTTPRequestBody{Kind: common.BodyJSON, Value: input}, nil)
	if err != nil || bad != nil {
		t.Fatalf("parse: %v %v", bad, err)
	}
	if parsed.model != "m" || parsed.payload.Field("model") != j.Undefined || parsed.payload.Field("system") != text || parsed.payload.Field("messages") != messages {
		t.Fatal("expected separate model and original lazy system and messages")
	}
}
