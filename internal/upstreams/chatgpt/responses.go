package chatgpt

import (
	"context"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	oa "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const turnHeader = "x-codex-turn-metadata"
const omittedTurnField = "tool_namespaces_info"

func TrimHeader(headers p.Headers, name string) (any, error) {
	value, _, err := headers.Get(name)
	if err != nil {
		return nil, err
	}
	if value = j.Trim(value); value != "" {
		return value, nil
	}
	return nil, nil
}

func StringField(o *j.Object, key string) any {
	if s := j.Trim(text(o, key)); s != "" {
		return s
	}
	return nil
}

func ClientMetadata(payload *j.Object) *j.Object {
	return object(payload, "client_metadata").ShallowCopy()
}

func StripUnsupportedFields(payload *j.Object) *j.Object {
	out := payload.ShallowCopy()
	for _, k := range []string{"max_output_tokens", "temperature", "top_p", "frequency_penalty", "presence_penalty", "user", "metadata", "prompt_cache_retention", "safety_identifier", "stream_options"} {
		out.Delete(k)
	}
	return out
}

func InjectDefaultInstructions(payload *j.Object, lite bool) *j.Object {
	if value, ok := payload.Text("instructions"); lite || ok && j.IsTextNonEmpty(value) {
		return payload
	}
	out := payload.ShallowCopy()
	out.Set("instructions", "You're a helpful assistant.")
	return out
}

var compactFields = []string{"tools", "parallel_tool_calls", "reasoning", "text"}

func CompactBody(payload *j.Object, model string) *j.Object {
	out := oa.CompactPayload(payload)
	out.Set("model", model)
	for _, k := range compactFields {
		if v := payload.Field(k); v != j.Undefined {
			out.Set(k, v)
		}
	}
	return out
}

func ResponsesBody(payload *j.Object, model string, identity RequestIdentity, turnMetadataJSON string, callerClientMetadata *j.Object) *j.Object {
	out := payload.ShallowCopy()
	out.Set("model", model)
	out.Set("store", false)
	out.Set("stream", true)
	out.Set("client_metadata", mergeClientMetadata(identity, turnMetadataJSON, callerClientMetadata))
	if out.Field("prompt_cache_key") == j.Undefined {
		out.Set("prompt_cache_key", identity.ThreadID)
	}
	return out
}

func WebSocketBody(payload *j.Object, model string, identity RequestIdentity, turnMetadataJSON string, callerClientMetadata *j.Object, responsesLite bool) *j.Object {
	out := oa.WebSocketBody(payload, model)
	out.Set("store", false)
	metadata := mergeClientMetadata(identity, turnMetadataJSON, callerClientMetadata)
	if responsesLite {
		metadata.Set(LiteMetadataKey, "true")
	}
	out.Set("client_metadata", metadata)
	if out.Field("prompt_cache_key") == j.Undefined {
		out.Set("prompt_cache_key", identity.ThreadID)
	}
	return out
}

type responsesContext struct {
	identity       RequestIdentity
	clientMetadata *j.Object
	turnMetadata   TurnMetadataJSON
	lite           bool
	control        func(string) c.ControlEventHandler
}

func hasCompactionTrigger(input *j.Array) bool {
	if input == nil {
		return false
	}
	for _, item := range input.Items() {
		if object, _ := item.(*j.Object); object.Field("type") == "compaction_trigger" {
			return true
		}
	}
	return false
}

var ResponsesContextSpace = p.DefineSpace()
var contextKey = p.NewKey[responsesContext]("chatgpt.responsesContext")
var deriveContext = p.StepDef{
	Name:    "chatgpt:derive-openai-responses-context",
	Request: p.Edge{Needs: p.Spec{c.RequestModel.Required(), c.Payload.Required(), c.Action.Required(), accountKey.Required(), c.InboundHTTPHeaders.Required()}, Provides: p.Spec{contextKey.Required()}, Consumes: p.Keys{c.InboundHTTPHeaders}},
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		lite, err := ModelUsesResponsesLite(c.RequestModel.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		headers := c.InboundHTTPHeaders.Get(req)
		payload := c.ObjectPayload.Get(req)
		clientMetadata := ClientMetadata(payload)
		clientMetadata.Delete(LiteMetadataKey)
		clientTurnMetadata, err := CallerTurnMetadata(headers, clientMetadata)
		if err != nil {
			return p.Record{}, err
		}
		account := accountKey.Get(req)
		input, _ := payload.Array("input")
		var prefixHasher oa.Hasher
		if store := c.ServicesOf(scope).ResponsesSession; store != nil {
			prefixHasher = store.PrefixHasher()
		}
		identity, err := BuildRequestIdentity(RequestIdentityArgs{
			Headers:            headers,
			OpenAIDeviceID:     text(account.Account, "openaiDeviceId"),
			Input:              input,
			Instructions:       payload.Field("instructions"),
			ClientMetadata:     clientMetadata,
			ClientTurnMetadata: clientTurnMetadata,
			PrefixHasher:       prefixHasher,
		})
		if err != nil {
			return p.Record{}, err
		}
		options := TurnMetadataOptions{RequestKind: "turn"}
		if c.Action.Get(req) == c.ActionCompact {
			options = TurnMetadataOptions{RequestKind: "compaction"}
		} else if hasCompactionTrigger(input) {
			options = CompactionV2TurnMetadata
		}
		rc := responsesContext{
			identity:       identity,
			clientMetadata: clientMetadata,
			turnMetadata:   BuildTurnMetadataJSON(identity, options, clientTurnMetadata),
			lite:           lite,
		}
		rc.control = controlEvents(ctx, c.ServicesOf(scope).Repo, account.Identity.Field("chatgptAccountId"), scope.Log())
		return scope.Next(req.Without(c.InboundHTTPHeaders).With(contextKey.Of(rc))).Wait()
	},
}

var shapePayload = p.StepDef{
	Name: "chatgpt:shape-openai-responses-payload", Request: p.Edge{Needs: p.Spec{c.Payload.Required(), contextKey.Required()}, Provides: p.Spec{c.Payload.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		payload := InjectDefaultInstructions(StripUnsupportedFields(c.ObjectPayload.Get(req)), contextKey.Get(req).lite)
		return scope.Next(req.With(c.Payload.Of(payload))).Wait()
	},
}

func transformEvents(req p.Record, scope *p.StepScope, fn func(*j.Object) (*j.Object, error)) (p.Record, error) {
	call := scope.Next(req)
	res, err := call.Wait()
	if err != nil {
		return p.Record{}, err
	}
	result := c.Response.Get(res)
	if c.Action.Get(req) != c.ActionGenerate || !result.OK() {
		return res, nil
	}
	stream, err := p.TransformCallStream(scope, call, result.Value.Body.(p.Stream[*j.Object]), func(event *j.Object, out *p.Emitter[*j.Object]) error {
		item, err := fn(event)
		if err == nil {
			out.Emit(item)
		}
		return err
	})
	if err != nil {
		return p.Record{}, err
	}
	return res.With(c.Response.Of(c.OperationOK(result.Value.Head, stream))), nil
}

var streamEdge = p.Edge{Needs: responseSpec, Provides: responseSpec}
var liteMembrane = p.StepDef{
	Name: "chatgpt:openai-responses:apply-responses-lite", Request: p.Edge{Needs: p.Spec{c.Payload.Required(), c.Action.Required(), contextKey.Required()}, Provides: p.Spec{c.Payload.Required()}}, Response: streamEdge,
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		rc := contextKey.Get(req)
		if !rc.lite {
			return scope.Next(req).Wait()
		}
		body := c.ObjectPayload.Get(req)
		if j.IsLazyText(body.Field("instructions")) || j.ContainsLazyText(body.Field("tools")) {
			v, err := j.UnspillFields(ctx, body, c.ServicesOf(scope).FileStore, func(parent *j.Object, k string) bool { return parent == body && (k == "instructions" || k == "tools") })
			if err != nil {
				return p.Record{}, err
			}
			body = v.(*j.Object)
		}
		out, moved, err := EncodeResponsesLite(body, rc.identity.ThreadID)
		if err != nil {
			return p.Record{}, err
		}
		req = req.With(c.Payload.Of(out))
		if moved.Len() == 0 {
			return scope.Next(req).Wait()
		}
		return transformEvents(req, scope, func(event *j.Object) (*j.Object, error) { return ProjectMovedFields(event, moved), nil })
	},
}

var restoreOutput = p.StepDef{
	Name: "chatgpt:openai-responses:restore-responses-output", Request: p.Edge{Needs: p.Spec{c.Action.Required()}}, Response: streamEdge,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		return transformEvents(req, scope, NewOutputRestorer().Restore)
	},
}

var ensureSSE = p.StepDef{
	Name: "chatgpt:openai-responses:ensure-sse-content-type", Request: p.Edge{Needs: p.Spec{c.Action.Required()}}, Response: p.Edge{Needs: p.Spec{c.OutboundHTTPRaw.Required()}, Provides: p.Spec{c.OutboundHTTPRaw.Required()}},
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil || c.Action.Get(req) != c.ActionGenerate {
			return res, err
		}
		raw := c.OutboundHTTPRaw.Get(res)
		head := &raw.Value.Head
		if raw.OK() && head.Status >= 200 && head.Status < 300 {
			ct, err := TrimHeader(head.Headers, "content-type")
			if err != nil {
				return p.Record{}, err
			}
			if ct == nil {
				head.Headers = head.Headers.With(p.Plain("content-type", "text/event-stream"))
				res = res.With(c.OutboundHTTPRaw.Of(raw))
			}
		}
		return res, nil
	},
}

func maxMessageBytes(handshake []httpx.HeaderLine) (int64, bool) {
	for _, h := range handshake {
		if !strings.EqualFold(h.Name, MaxMessageBytesHeader) {
			continue
		}
		s := strings.TrimPrefix(j.Trim(h.Value), "+")
		var n int64
		for _, ch := range s {
			if ch < '0' || ch > '9' {
				break
			}
			n = n*10 + int64(ch-'0')
			if n > 1<<53-1 {
				break
			}
		}
		if n > 0 && n <= 1<<53-1 {
			return n, true
		}
	}
	return 0, false
}

func controlEvents(ctx context.Context, repo *c.RuntimeRepo, id any, log *p.Logger) func(string) c.ControlEventHandler {
	return func(upstreamID string) c.ControlEventHandler {
		return func(event *j.Object, detach c.DetachFunc) (bool, error) {
			switch event.Field("type") {
			case "codex.rate_limits":
				snapshot, err := ParseQuotaEvent(event, time.Now())
				if err != nil || snapshot == nil {
					return true, err
				}
				ref := AccountRef{repo, upstreamID, id}
				return true, ref.detachQuota(ctx, detach, log, snapshot, "ChatGPT WebSocket quota snapshot persistence failed")
			case "codex.response.metadata", "responsesapi.websocket_timing":
				return true, nil
			}
			return false, nil
		}
	}
}

func post(path string, headers p.Headers, body *j.Object) c.HTTPRequest {
	return c.HTTPRequest{Method: "POST", URL: BackendBase + path, Headers: headers, Body: common.HTTPRequestBody{Kind: common.BodyJSON, Value: body}}
}
