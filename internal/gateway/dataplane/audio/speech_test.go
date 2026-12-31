package audio

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
)

func TestParseSpeech(t *testing.T) {
	for _, tc := range []struct {
		body, want, err string
		stream          bool
	}{
		{"not JSON", "", "be valid JSON.", false},
		{"[]", "", "be an object.", false},
		{`{"model":"","input":"text"}`, "", "include a model string.", false},
		{`{"model":"speech","input":42}`, "", "include an input string.", false},
		{`{"model":"speech","input":"","stream_format":"sse","voice":"test"}`, "speech", "", true},
		{`{"model":"speech","input":"text","stream_format":true}`, "speech", "", false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			v, err := jsonx.Parse(tc.body)
			body := common.HTTPRequestBody{Kind: common.BodyJSON, Value: v}
			if err != nil {
				body.Kind = common.BodyInvalidJSON
			}
			model, payload, stream, msg := parseSpeech(body)
			if tc.err != "" {
				if msg != "OpenAI Audio Speech request body must "+tc.err {
					t.Fatalf("message = %q", msg)
				}
				return
			}
			original := v.(*jsonx.Object)
			if msg != "" || model != tc.want || stream != tc.stream || payload.Has("model") || !original.Has("model") || payload.Field("input") != original.Field("input") || payload.Field("voice") != original.Field("voice") {
				t.Fatalf("parseSpeech = %q, %#v, %t, %q", model, payload, stream, msg)
			}
		})
	}
}

func TestSpeechUsage(t *testing.T) {
	for _, tc := range []struct {
		name, event string
		complete    bool
		request     bool
		tokens      bool
	}{
		{"binary complete", "", true, true, false},
		{"binary interrupted", "", false, false, false},
		{"SSE in-band error", `{"error":{"message":"failed"}}`, true, true, false},
		{"SSE done without usage", `{"type":"speech.audio.done"}`, true, true, false},
		{"SSE done with valid usage", `{"type":"speech.audio.done","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`, true, true, true},
		{"SSE done with wrong total", `{"type":"speech.audio.done","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":6}}`, true, true, false},
		{"SSE done with fractional usage", `{"type":"speech.audio.done","usage":{"input_tokens":-0.5,"output_tokens":3,"total_tokens":2.5}}`, true, true, false},
		{"SSE done with nonobject usage", `{"type":"speech.audio.done","usage":[2,3,5]}`, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := speechUsage{entry: common.RequestOnlyUsageEntry(contracts.MeteredModelIdentity{})}
			item := openaiaudio.SpeechItem{Bytes: []byte("audio")}
			if tc.event != "" {
				v, err := jsonx.Parse(tc.event)
				if err != nil {
					t.Fatal(err)
				}
				item = openaiaudio.SpeechItem{Event: v.(*jsonx.Object)}
			}
			if item.Event == nil && speechInBandError(item) {
				t.Fatal("raw audio reported an in-band error")
			}
			if err := u.Observe(item); err != nil {
				t.Fatal(err)
			}
			entries, err := u.Finish(common.StreamUsageCompletionStatus{CompletedNormally: tc.complete})
			if err != nil || (len(entries) == 1) != tc.request {
				t.Fatalf("usage entries = %+v, %v", entries, err)
			}
			if tc.request {
				fields := entries[0].Quantities
				if fields.Has("input_tokens") != tc.tokens || fields.Has("output_tokens") != tc.tokens || (tc.tokens && (fields.Field("input_tokens") != "2" || fields.Field("output_tokens") != "3")) {
					t.Fatalf("unexpected usage fields: %v", fields)
				}
			}
		})
	}
}
