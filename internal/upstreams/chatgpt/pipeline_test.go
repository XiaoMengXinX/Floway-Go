package chatgpt_test

import (
	"errors"
	"reflect"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	oa "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	t "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	ct "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
)

func pipelineHandlers(h t.Handlers) {
	h["stagePorts"] = func(tc *t.Case) { tc.Check(v.Ports(g.Stages[symbol(tc)]), nil) }
	h["chatgptUpstreamRegistration"] = func(tc *t.Case) {
		r := g.Registration
		ops := j.NewArray()
		for _, op := range []c.ProtocolOp{c.OpenAIResponses, c.AlphaSearch, c.OpenAIImagesGenerations, c.OpenAIImagesEdits} {
			if r.Pipelines[op] != nil {
				ops.Append(string(op))
			}
		}
		if len(r.Pipelines) != ops.Len() {
			tc.Fatal("unexpected operation")
		}
		keys := j.NewArray()
		rv := reflect.ValueOf(r).Elem()
		for i := range rv.NumField() {
			if !rv.Field(i).IsZero() {
				k := rv.Type().Field(i).Name
				keys.Append(strings.ToLower(k[:1]) + k[1:])
			}
		}
		tc.Check(j.NewObject(j.M("kind", r.Kind), j.M("catalogMode", string(r.CatalogMode)), j.M("pipelines", ops), j.M("keys", keys)), nil)
	}
	h["trimHeader"] = func(tc *t.Case) { tc.Check(g.TrimHeader(ct.Headers(tc.Arg(0)), str(tc, 1))) }
	h["stringField"] = func(tc *t.Case) { tc.Check(g.StringField(arg(tc, 0), str(tc, 1)), nil) }
	h["callerTurnMetadata"] = func(tc *t.Case) {
		got, err := g.CallerTurnMetadata(ct.Headers(tc.Arg(0)), arg(tc, 1))
		ct.Check(tc, got, err)
	}
	h["clientChatGPTClientMetadata"] = func(tc *t.Case) { tc.Check(g.ClientMetadata(arg(tc, 0)), nil) }
	h["contentSessionId"] = func(tc *t.Case) {
		got, err := g.ContentSessionID(ct.Hasher{}, tc.Arg(0))
		ct.Check(tc, got, err)
	}
	h["buildChatGPTClientMetadata"] = func(tc *t.Case) {
		ct.Check(tc, g.BuildClientMetadata(decodeIdentity(arg(tc, 0)), str(tc, 1)), nil)
	}
	h["buildChatGPTTurnMetadataJson"] = func(tc *t.Case) {
		optionsArg := arg(tc, 1)
		options := g.TurnMetadataOptions{RequestKind: v.Text(optionsArg, "requestKind")}
		if compaction, ok := optionsArg.Object("compaction"); ok {
			options.Compaction = compaction
		}
		var overrides *j.Object
		if candidate, ok := tc.Arg(2).(*j.Object); ok {
			overrides = candidate
		}
		turn := g.BuildTurnMetadataJSON(decodeIdentity(arg(tc, 0)), options, overrides)
		ct.Check(tc, j.NewObject(j.M("body", turn.Body), j.M("header", turn.Header)), nil)
	}
	h["buildChatGPTRequestIdentity"] = func(tc *t.Case) {
		req := arg(tc, 0)
		input, _ := req.Field("input").(*j.Array)
		clientMetadata, _ := req.Field("clientMetadata").(*j.Object)
		clientTurnMetadata, _ := req.Field("clientTurnMetadata").(*j.Object)
		var hasher oa.Hasher
		if flag, ok := req.Bool("hasher"); !ok || flag {
			hasher = ct.Hasher{}
		}
		got, err := g.BuildRequestIdentity(g.RequestIdentityArgs{
			Headers:            ct.Headers(req.Field("headers")),
			OpenAIDeviceID:     v.Text(req, "openaiDeviceId"),
			Input:              input,
			Instructions:       req.Field("instructions"),
			ClientMetadata:     clientMetadata,
			ClientTurnMetadata: clientTurnMetadata,
			PrefixHasher:       hasher,
		})
		ct.Check(tc, j.NewObject(
			j.M("installationId", got.InstallationID),
			j.M("sessionId", got.SessionID),
			j.M("threadId", got.ThreadID),
			j.M("clientRequestId", got.ClientRequestID),
			j.M("turnId", got.TurnID),
			j.M("windowId", got.WindowID),
		), err)
	}
	h["stripChatGPTUnsupportedFields"] = func(tc *t.Case) { tc.Check(g.StripUnsupportedFields(arg(tc, 0)), nil) }
	h["injectChatGPTDefaultInstructions"] = func(tc *t.Case) { tc.Check(g.InjectDefaultInstructions(arg(tc, 0), tc.Arg(1) == true), nil) }
	h["buildChatGPTOpenAIResponsesCompactBody"] = func(tc *t.Case) { tc.Check(g.CompactBody(arg(tc, 0), str(tc, 1)), nil) }
	h["buildChatGPTOpenAIResponsesBody"] = responseBody
	h["buildChatGPTOpenAIResponsesWebSocketBody"] = responseBody
	h["encodeChatGPTResponsesLiteRequest"] = func(tc *t.Case) {
		var payload *j.Object
		raw := v.Array(tc.Raw, "args").At(0).(*j.Object)
		if chunks := v.Array(v.Obj(raw, "instructions"), "$lazyText"); chunks != nil {
			payload = raw.ShallowCopy()
			payload.Set("instructions", j.NewText(j.BlobChunk(j.BlobRef{Encoding: j.BlobUTF8, TextByteLength: int64(len(chunks.At(0).(string)))})))
		} else {
			payload = arg(tc, 0)
		}
		body, moved, err := g.EncodeResponsesLite(payload, str(tc, 1))
		tc.Check(j.NewObject(j.M("body", body), j.M("movedFields", moved)), err)
	}
	h["projectMovedChatGPTResponsesFields"] = func(tc *t.Case) { tc.Check(g.ProjectMovedFields(arg(tc, 0), arg(tc, 1)), nil) }
	h["createChatGPTResponsesOutputRestorer"] = func(tc *t.Case) {
		restore := g.NewOutputRestorer()
		results := j.NewArray()
		for _, item := range t.Arg[*j.Array](tc, 0).All() {
			got, err := restore.Restore(item.(*j.Object))
			switch {
			case err != nil:
				results.Append(t.ErrorOf(err))
			case got == item:
				results.Append("same")
			default:
				results.Append(got)
			}
		}
		tc.Check(results, nil)
	}
	h["chatgptSynthetic503"] = func(tc *t.Case) {
		r := g.Synthetic503(str(tc, 0))
		tc.Check(t.AnyOrder(j.NewObject(j.M("ok", r.OK()), j.M("error", ct.Value(r.Err)))), nil)
	}
	h["parseChatGPTUpstreamError"] = func(tc *t.Case) {
		o := arg(tc, 0)
		e := &c.OperationError{Kind: c.FailureKind(v.Text(o, "kind")), Protocol: o.Field("error")}
		if e.Kind == c.FailureTransport {
			e.Cause = errors.New(o.Field("error").(*t.Error).Message)
		}
		if body, ok := o.Object("body"); ok {
			switch body.Field("kind") {
			case "text":
				e.Body.Kind = common.BodyText
				e.Body.Text = v.Text(body, "text")
			case "json":
				e.Body.Kind = common.BodyJSON
				e.Body.Value = body.Field("value")
			case "bytes":
				e.Body.Kind = common.BodyBytes
				e.Body.Bytes = body.Field("bytes").([]byte)
			}
		}
		code, msg := g.ParseUpstreamError(e)
		tc.Check(j.NewObject(j.M("code", code), j.M("message", msg)), nil)
	}
	options := ct.Options{Pipelines: g.Pipelines, CaptureLogs: g.CaptureLogs}
	scenario := ct.Scenario(options)
	for _, name := range []string{"scenario-auth", "scenario-images-search", "scenario-responses"} {
		h[name] = scenario
	}
	h["scenario-websocket"] = func(tc *t.Case) {
		opts := options
		if tc.Raw.Field("name") == "control frames, restored output and continuation" {
			opts.NormalizeTrace = normalizeQuotaTrace
		}
		ct.Scenario(opts)(tc)
	}
}

func normalizeQuotaTrace(want, got []any) {
	if len(want) < 4 || len(got) != len(want) {
		return
	}
	tail := len(want) - 4
	for i, name := range []string{"repo.saveState", "repo.metric", "ws.setState", "item"} {
		if want[tail+i].(*j.Array).At(0) != name {
			return
		}
	}
	// Quota persistence and terminal delivery each preserve their own order.
	var quota, delivery []any
	for _, entry := range got[tail:] {
		switch entry.(*j.Array).At(0) {
		case "repo.saveState", "repo.metric":
			quota = append(quota, entry)
		case "ws.setState", "item":
			delivery = append(delivery, entry)
		default:
			return
		}
	}
	copy(got[tail:], append(quota, delivery...))
}

func decodeIdentity(o *j.Object) g.RequestIdentity {
	return g.RequestIdentity{
		InstallationID:  v.Text(o, "installationId"),
		SessionID:       v.Text(o, "sessionId"),
		ThreadID:        v.Text(o, "threadId"),
		ClientRequestID: v.Text(o, "clientRequestId"),
		TurnID:          v.Text(o, "turnId"),
		WindowID:        v.Text(o, "windowId"),
	}
}

func responseBody(tc *t.Case) {
	payload := arg(tc, 0)
	identity := decodeIdentity(arg(tc, 2))
	turnMetadataJSON := str(tc, 3)
	callerMetadata := arg(tc, 4)
	var got *j.Object
	if strings.Contains(symbol(tc), "WebSocket") {
		got = g.WebSocketBody(payload, str(tc, 1), identity, turnMetadataJSON, callerMetadata, tc.Arg(5) == true)
	} else {
		got = g.ResponsesBody(payload, str(tc, 1), identity, turnMetadataJSON, callerMetadata)
	}
	tc.Check(got, nil)
}
