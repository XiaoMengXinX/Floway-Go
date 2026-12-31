package openairesponses

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	c "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func TestResponsesInputTokens(t *testing.T) {
	previous, err := core.Registry.ReplaceAllBuiltinsForTesting([]*core.Registration{{Kind: "custom", Pipelines: custom.Pipelines}})
	mustOK(t, err)
	t.Cleanup(func() { _, err := core.Registry.ReplaceAllBuiltinsForTesting(previous); mustOK(t, err) })
	targets := map[core.ProtocolOp]*p.Pipeline{
		core.AnthropicMessagesCountTokens:     anthropicmessages.CountTokensTarget,
		core.GeminiGenerateContentCountTokens: geminigeneratecontent.CountTokensTarget,
	}
	entry, err := p.Compile(NewInputTokensRoute(targets).Pipeline)
	mustOK(t, err)

	for _, tc := range []struct {
		name, input, models, wantPayload, wantResult string
		target                                       core.ProtocolOp
		status                                       int
	}{
		{"omitted", `{"model":"gpt-test","store":true,"stream":true,"max_output_tokens":12,"instructions":"count these"}`, `{}`, `{"max_output_tokens":12,"instructions":"count these","input":[]}`, `{"object":"response.input_tokens","input_tokens":14}`, countOp, 200},
		{"null", `{"model":"gpt-test","input":null,"instructions":null}`, `{}`, `{"input":[],"instructions":null}`, `{"object":"response.input_tokens","input_tokens":14}`, countOp, 200},
		{"retained previous response", `{"model":"gpt-test","previous_response_id":"resp_prior","input":"new","store":true}`, `{}`, "", `{"object":"response.input_tokens","input_tokens":14}`, countOp, 200},
		{"other key previous response", `{"model":"gpt-test","previous_response_id":"resp_prior","input":"new"}`, `{}`, "", "", "", 400},
		{"missing previous response", `{"model":"gpt-test","previous_response_id":"resp_missing","input":"hi"}`, `{}`, "", "", "", 400},
		{"invalid custom tool", `{"model":"gpt-test","input":"hello","tools":[{"type":"custom","name":"f","format":{"type":"bad"}}]}`, `{"upstreams":[{"models":[{"options":{"openaiResponsesCustomTools":"shim"}}]}]}`, "", "", "", 400},
		{"gemini omit", `{"model":"gpt-test","input":[{"type":"function_call","call_id":"c","name":"f","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":"ok"}]}`, `{"upstreams":[{"models":[{"endpoints":{"geminiGenerateContent":{}},"options":{"geminiGenerateContentMissingThoughtSignature":"omit"}}]}]}`, "", `{"object":"response.input_tokens","input_tokens":14}`, core.GeminiGenerateContentCountTokens, 200},
		{"translated", `{"model":"gpt-test","input":"hello","stream":true,"max_output_tokens":40}`, `{"upstreams":[{"models":[{"endpoints":{"anthropicMessages":{}}}]}]}`, "", `{"object":"response.input_tokens","input_tokens":14}`, core.AnthropicMessagesCountTokens, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotPayload *j.Object
			old := c.SetDispatchUpstreamOverridesForTesting(c.UpstreamDispatchTestOverrides{"custom": {tc.target: func(_ context.Context, req p.Record, _ *p.BranchScope) (p.Record, error) {
				gotPayload = core.ObjectPayload.Get(req)
				out := hostedSchema(`{"input_tokens":14}`)
				if tc.target == core.GeminiGenerateContentCountTokens {
					out = hostedSchema(`{"totalTokens":14}`)
				}
				if tc.target == countOp {
					out = hostedSchema(tc.wantResult)
				}
				return p.NewRecord(core.Response.Of(core.OperationOK(core.ResponseHead{Status: 200}, out)), core.DialStartedAt.Of(time.Now())), nil
			}}})
			defer c.SetDispatchUpstreamOverridesForTesting(old)
			db := &scenarioDB{raw: hostedSchema(tc.models), usage: j.NewArray()}
			r, closeDB := db.open()
			defer closeDB()
			settings := contracts.ResolveClientSettings(nil, nil, nil)
			auth := &c.GatewayAuth{APIKey: &repo.APIKey{ID: "key_input_tokens_test", ServerSecret: strings.Repeat("ab", 32)}, User: &repo.User{ID: 1, IsAdmin: true}, ClientSettings: &settings}
			services := &c.GatewayServices{Auth: auth, GatewayRepo: r, StartedAt: time.Now(), RuntimeLocation: "LOCAL"}
			ctx := t.Context()
			var recorded *writeRecorder
			if tc.name == "retained previous response" || tc.name == "other key previous response" {
				h, err := c.ResponsesContentHasherFor(auth)
				mustOK(t, err)
				recorded = &writeRecorder{memoryBacking: newSessionMemory().scoped(h)}
				start := newStateStore(auth.APIKey.ID, h, nil, recorded, true)
				start.now = func() time.Time { return services.StartedAt.Add(-24 * time.Hour) }
				item := hostedSchema(`{"id":"msg_prior","type":"message","role":"user","content":"prior text"}`)
				mustOK(t, start.stageInputItems(j.NewArray(item)))
				mustOK(t, start.commitSnapshot(ctx, "resp_prior", false, nil))
				recorded.inserts, recorded.refreshes, recorded.snapshotsWritten = nil, nil, nil
				ctx = context.WithValue(ctx, backingFactoryKey{}, func(*repo.Repo, int64, int64, platform.FileStore) (backing, error) { return recorded, nil })
				if tc.name == "other key previous response" {
					auth.APIKey.ID = "key_other"
				}
			}
			host := p.NewHost(ctx, p.HostOptions{})
			request := p.NewRecord(c.InboundHTTPURL.Of("https://gateway.test/v1/responses/input_tokens"), c.InboundHTTPMethod.Of("POST"), core.InboundHTTPHeaders.Of(p.Headers{}), c.InboundHTTPBody.Of(c.HTTPRequestBody{Kind: c.BodyJSON, Value: hostedSchema(tc.input)}))
			call := host.Run(entry, request, services)
			response, err := call.Wait()
			mustOK(t, err)
			got := c.InboundHTTPResponseKey.Get(response)
			data, _, err := c.SerializeBufferedHTTPResponseBody(got.Body)
			mustOK(t, err)
			mustOK(t, host.Cancel(call))
			host.DrainBackground()
			mustOK(t, host.Close())
			if got.Head.Status != tc.status || tc.wantResult != "" && string(data) != tc.wantResult {
				t.Fatalf("status %d, response %s", got.Head.Status, data)
			}
			if tc.name == "invalid custom tool" && (!strings.Contains(string(data), "Cannot lower an unrecognized custom tool format") || db.performanceWrites != 0) {
				t.Fatalf("response %s, performance writes %d", data, db.performanceWrites)
			}
			if tc.target == core.GeminiGenerateContentCountTokens {
				part := asObj(arr(asObj(arr(gotPayload, "contents").At(0)), "parts").At(0))
				if !part.Has("functionCall") || part.Has("thoughtSignature") {
					t.Fatalf("unexpected Gemini call: %v", part)
				}
			}
			if tc.target == "" && gotPayload != nil {
				t.Fatal("invalid count request reached the upstream")
			}
			if tc.wantPayload != "" {
				wire, err := j.Encode(gotPayload)
				mustOK(t, err)
				if string(wire) != tc.wantPayload {
					t.Fatalf("shaped payload %s", wire)
				}
			}
			if tc.target == core.AnthropicMessagesCountTokens {
				if gotPayload == nil || !gotPayload.Has("messages") || gotPayload.Has("stream") || gotPayload.Has("max_tokens") {
					t.Fatalf("translated count payload contains generation parameters: %v", gotPayload)
				}
			}
			if tc.name == "retained previous response" {
				if gotPayload == nil || gotPayload.Has("previous_response_id") || arr(gotPayload, "input").Len() != 2 || str(asObj(arr(gotPayload, "input").At(0)), "content") != "prior text" {
					t.Fatalf("persistent history was not hydrated: %v", gotPayload)
				}
			}
			if recorded != nil && (len(recorded.inserts) != 0 || len(recorded.refreshes) != 0 || len(recorded.snapshotsWritten) != 0) {
				t.Fatal("counting changed persisted history or its expiry")
			}
			if db.usage.Len() != 0 {
				t.Fatal("token counting recorded billable usage")
			}
		})
	}
}
