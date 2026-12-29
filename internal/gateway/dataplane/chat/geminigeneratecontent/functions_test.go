package geminigeneratecontent

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestFunctions(t *testing.T) {
	for _, name := range []string{"parse-http", "shape", "errors", "usage", "hosted-tools", "affinity"} {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", testvec.Options{Markers: vectorOptions.Markers, Parallel: true}, functionVector)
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
	if h := field(o, "head"); h != nil {
		e.Head = &core.ResponseHead{Status: number(h, "status"), Headers: coretest.Headers(h.Field("headers"))}
	}
	if b := field(o, "body"); b != nil {
		bytes, _ := b.Field("bytes").([]byte)
		e.Body = protocol.BufferedHTTPBody{Kind: protocol.BodyKind(str(b, "kind")), Value: b.Field("value"), Text: str(b, "text"), Bytes: bytes}
	}
	if e.Kind == core.FailureTransport {
		e.Cause = exchangeError(field(o, "error"))
	}
	if e.Kind == core.FailureAborted && o.Has("reason") {
		e.Cause = &p.Thrown{Value: o.Field("reason")}
	}
	return e
}
func functionVector(c *testvec.Case) {
	if c.Raw.Has("affinity") {
		affinityVector(c)
		return
	}
	a, b, d := c.Arg(0), c.Arg(1), c.Arg(2)
	o := as(a)
	symbol := str(c.Raw, "symbol")
	var got any
	var err error
	switch symbol {
	case "parseGeminiGenerateContentUrl":
		m, action, msg := parseURL(a.(string))
		if msg != "" {
			got = fields("ok", false, "status", j.Int(404), "message", msg)
		} else {
			got = fields("ok", true, "value", fields("model", m, "action", action))
		}
	case "parseGeminiJsonObjectBody":
		v, msg := parseBody(testbody.RequestBody(o))
		if msg != "" {
			got = fields("ok", false, "message", msg)
		} else {
			got = fields("ok", true, "value", v)
		}
	case "normalizeGeminiGenerateContentEmptyToolsToolChoice":
		got = normalizeTools(o, as(b))
	case "applyGeminiGenerateContentRoleCompatibility":
		got, err = applyRoles(o, as(b))
	case "geminiGenerateContentTargetPicker":
		target, e := findTarget(o, as(b))
		check(c, e)
		if target == "" {
			got = fields("canServe", false)
		} else {
			got = fields("canServe", true, "pick", string(target), "image", isImageTarget(target))
		}
	case "geminiGenerateContentTargetPicker.pick":
		_, err = pickTarget(o, as(b))
	case "geminiGenerateContentGatewayError":
		got = gatewayError(testvec.IntArg(c, 0), b.(string), d)
	case "geminiGenerateContentInputError":
		got = inputError(&translation.InputError{Message: str(o, "message"), Param: stringPtr(o, "param"), Code: stringPtr(o, "code")})
	case "geminiGenerateContentMissingModelError":
		got = missingModel(a.(string))
	case "geminiGenerateContentUnsupportedModelError":
		got = unsupportedModel(a.(string))(b.(string))
	case "geminiGenerateContentRoutingUnavailableError":
		got = unavailable(a.(string))

	case "operationErrorToGeminiGenerateContentErrorEvent":
		got = errorEvent(operationFailure(o))
	case "renderGeminiGenerateContentError":
		v, e := renderError(operationFailure(o))
		err = e
		got = fields("head", coretest.Value(v.Head), "body", coretest.Value(v.Body))
	case "sumGeminiGenerateContentUsage":
		got, err = sumUsage(o, as(b))
	case "formatSearchResults":
		got = formatSearchResults(a.(*j.Array))
	case "mergeGroundingMetadata":
		got = mergeGrounding(o, as(b))
	case "buildHostedToolExecutionResult":
		got = buildResult(str(o, "toolType"), field(o, "toolCallArgs"), field(o, "response"), field(o, "toolResponse"), arr(o, "responseParts"))
	case "hasServerToolInvocationHistory":
		got = hasHistory(o, stringsOf(b.(*j.Array))...)
	case "createHostedToolHistoryExpander":
		got, err = toolSpec{kind: "A", invalid: "bad replay", notice: "gone"}.expand(o, as(b))
	case "geminiGenerateContentUsageOptions.createStreamAccumulator":
		got, err = usageVector(c, o)
	case "createGeminiGenerateContentStreamCompletenessTracker":
		tracker := newTracker()
		for _, v := range a.(*j.Array).Items() {
			tracker.Observe(as(v))
		}
		got = tracker.IsComplete()

	default:
		c.Fatal(symbol)
	}
	if err == nil {
		if v, ok := got.(object); ok {
			if v == nil {
				got = j.Undefined
			} else if (o == v) != (c.Raw.Field("same") == true) {
				c.Error("result identity mismatch")
			}
		}
		if _, ok := got.(core.OperationResult); ok {
			got = coretest.Value(got)
		}
	}
	c.Check(testvec.AnyOrder(got), err)
}

func TestLazyCountTokensParse(t *testing.T) {
	text := j.NewText(j.BlobChunk(j.BlobRef{FileKey: "prompt", Encoding: j.BlobUTF8, RawByteLength: 3, TextByteLength: 3, JSONEscapedByteLength: 3}))
	parts := j.NewArray(j.NewObject(j.M("text", text)))
	contents := j.NewArray(content("user", parts))
	system := content("system", parts)
	request := j.NewObject(j.M("model", "m"), j.M("systemInstruction", system), j.M("contents", contents))
	for _, input := range []*j.Object{request, j.NewObject(j.M("contents", j.NewArray()), j.M("generateContentRequest", request))} {
		body, msg := parseBody(common.HTTPRequestBody{Kind: common.BodyJSON, Value: input})
		if msg != "" {
			t.Fatal(msg)
		}
		payload := extractCountTokensPayload(body)
		if payload.Has("model") || payload.Field("contents") != contents || payload.Field("systemInstruction") != system {
			t.Fatal("expected selected request's lazy parts without model")
		}
	}
}
