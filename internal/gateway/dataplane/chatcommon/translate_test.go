package chatcommon

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	translation "github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestCountTokens(t *testing.T) {
	head := core.ResponseHead{Status: 201, Headers: p.Headers{p.Plain("x-test", "1")}}
	for _, tc := range []struct {
		api   core.ProtocolOp
		body  string
		count int64
	}{
		{core.AnthropicMessages, `{"input_tokens":0,"total_tokens":3}`, 0},
		{core.AnthropicMessages, `{"input_tokens":1.5,"total_tokens":9}`, 9},
		{core.GeminiGenerateContent, `{"totalTokens":7}`, 7},
		{core.GeminiGenerateContent, `{"totalTokens":9007199254740992}`, -1},
		{core.AnthropicMessages, `{"total_tokens":"9"}`, -1},
	} {
		t.Run(tc.body, func(t *testing.T) {
			t.Parallel()
			res, err := ReshapeTranslatedCountTokens(reply(core.OperationOK(head, obj(t, tc.body))), TranslatedCountTokensOptions{
				TargetAPI: tc.api, EncodeCount: func(n int64) any { return n }, InvalidResponseError: func(msg string) *j.Object { return j.NewObject(j.M("message", msg)) },
			})
			if err != nil || common.UpstreamTranslation.Get(res).TargetAPI != string(tc.api) {
				t.Fatal(res, err)
			}
			r := core.Response.Get(res)
			if tc.count < 0 {
				e := core.OperationErrorOf(r)
				if e.Head.Status != 502 || !e.Head.Headers.Has("x-test") || text(e.Protocol.(*j.Object), "message") != "Invalid upstream token counting response." {
					t.Fatal(e)
				}
			} else if !r.OK() || r.Value.Head.Status != 201 || r.Value.Body != tc.count {
				t.Fatal(r)
			}
		})
	}
	failureHead := core.ResponseHead{Status: 503, Headers: head.Headers}
	res, err := ReshapeTranslatedCountTokens(reply(core.RawErrorResult(failureHead, protocol.BufferedHTTPBody{Kind: protocol.BodyText, Text: "  "})), TranslatedCountTokensOptions{
		TargetAPI: core.AnthropicMessages, FallbackErrorBody: func(status int, msg string) *j.Object { return j.NewObject(j.M("message", msg)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	e := core.OperationErrorOf(core.Response.Get(res))
	if text(e.Protocol.(*j.Object), "message") != "Upstream token counting request failed." || common.UpstreamTranslation.Get(res).ErrorEnvelope.Status != 503 {
		t.Fatal(e)
	}
}

type mockSource struct{}

func (mockSource) Name() roundtrip.Protocol           { return roundtrip.AnthropicMessages }
func (mockSource) Recognition() roundtrip.Recognition { return nil }
func (mockSource) Read(payload *j.Object) (*composition.SourceReading, error) {
	if payload.Has("bad") {
		return nil, translation.NewInputError("bad input")
	}
	return &composition.SourceReading{}, nil
}

func (mockSource) WriteError(payload *j.Object, status int) composition.SourceError {
	return composition.SourceError{Status: 409, Body: payload}
}

func (mockSource) WriteEvents(_ *j.Object, records composition.Records, _ roundtrip.TurnWriter, _ composition.Options) composition.Frames {
	return func(yield func(protocol.ProtocolFrame[*j.Object], error) bool) {
		for _, err := range records {
			if !yield(protocol.EventFrame(event("ping", 0)), err) {
				return
			}
		}
	}
}

type mockTarget struct{}

func (mockTarget) Name() roundtrip.Protocol            { return roundtrip.OpenAIResponses }
func (mockTarget) Unspill() composition.UnspillOptions { return composition.UnspillOptions{} }
func (mockTarget) ReadError(v any) (*j.Object, bool)   { o, ok := v.(*j.Object); return o, ok }
func (mockTarget) Write(_ ir.Header, _ []ir.Turn, o composition.Options) (composition.TargetRequest, error) {
	payload := j.NewObject(j.M("model", o.FallbackModel), j.M("max", o.FallbackMaxOutputTokens), j.M("set", o.FallbackMaxOutputTokensSet), j.M("sidecar", o.SidecarCodec != nil))
	return composition.TargetRequest{Payload: payload, ReadEvents: func(frames composition.Frames, _ roundtrip.TurnReader) composition.Records {
		return func(yield func(ir.Record, error) bool) {
			for f, err := range frames {
				if f.Done || !yield(ir.Ping{}, err) {
					return
				}
			}
		}
	}}, nil
}

func TestPairwise(t *testing.T) {
	for _, mode := range []string{"input", "protocol", "success"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			h := host(t, t.Context())
			meta := p.NewKey[string]("extra")
			response := common.GatewayCoreResponse.With(common.UpstreamTranslation.Optional(), meta.Optional())
			payload := j.NewObject()
			if mode == "input" {
				payload.Set("bad", true)
			}
			model := obj(t, `{"id":"m","limits":{"max_output_tokens":0}}`)
			tail := p.MustTerminal(p.TerminalDef{Name: "mock", Response: response,
				Execute: func(_ context.Context, _ p.Record, s *p.StageScope) (p.Record, error) {
					return ExecutePairwiseTranslation(PairwiseTranslationOptions{
						SourceAPI: core.AnthropicMessages, TargetAPI: core.OpenAIResponses, Model: model, Payload: payload, Scope: s, Translate: composition.Compose(mockSource{}, mockTarget{}),
						RenderInputError: func(e *translation.InputError) core.OperationResult {
							return core.ProtocolErrorResult(400, j.NewObject(j.M("message", e.Message)), nil)
						},
						CallTarget: func(target *j.Object) (p.Record, error) {
							if mode == "input" || target.Field("model") != "m" || target.Field("max") != j.Int(0) || target.Field("set") != true || target.Field("sidecar") != true {
								t.Error("unexpected call", target)
							}
							if mode == "protocol" {
								return reply(core.ProtocolErrorResult(403, j.NewObject(), nil)).With(meta.Of("value")), nil
							}
							stream, err := source(s, []*j.Object{event("target", 0)}, nil)
							return reply(core.OperationOK(core.ResponseHead{Status: 202}, stream)).With(meta.Of("value")), err
						},
					})
				}})
			res := runStages(t, h, p.Record{}, response, tail)
			r := core.Response.Get(res)
			m, exists := common.UpstreamTranslation.Lookup(res)
			if mode == "input" {
				if exists || r.OK() || core.OperationErrorOf(r).Head.Status != 400 {
					t.Fatal(r)
				}
				return
			}
			if !exists || m.TargetAPI != string(core.OpenAIResponses) || meta.Get(res) != "value" {
				t.Fatal(m)
			}
			if mode == "protocol" {
				if r.OK() || core.OperationErrorOf(r).Head.Status != 409 || m.ErrorEnvelope.Status != 403 {
					t.Fatal(r)
				}
				return
			}
			if !r.OK() || r.Value.Head.Status != 202 {
				t.Fatal(r)
			}
			s, _ := p.AsStream[*j.Object](r.Value.Body)
			out, err := collect(t, h, s)
			if err != nil || len(out) != 1 || text(out[0], "type") != "ping" {
				t.Fatal(out, err)
			}
		})
	}
}
func TestNullCountBodyAndExplicitStageName(t *testing.T) {
	for _, api := range []core.ProtocolOp{core.AnthropicMessages, core.GeminiGenerateContent} {
		_, err := ReshapeTranslatedCountTokens(reply(core.OperationOK(core.ResponseHead{}, nil)), TranslatedCountTokensOptions{TargetAPI: api})
		if _, ok := err.(*j.TypeError); !ok {
			t.Fatal(err)
		}
		if stageName(api, new(""), "suffix") != "" || stageName(api, nil, "suffix") == "" {
			t.Fatal(api)
		}
	}
}
