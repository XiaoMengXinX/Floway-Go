package protocols

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

type audioStore struct {
	translatetest.Store
	reads atomic.Int32
}

func (s *audioStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.reads.Add(1)
	return s.Store.Get(ctx, key)
}

func audioPayload(t *testing.T, raw string) *j.Object {
	t.Helper()
	v, err := j.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*j.Object)
}

func TestLazyAudioRoutes(t *testing.T) {
	const request = `{"stream":true,"input":[{"type":"function_call","name":"f","call_id":"c","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":[{"type":"input_audio"}]},{"type":"message","role":"user","content":[{"type":"input_audio"}]}]}`
	for _, tc := range []struct {
		name    string
		route   composition.Translator
		payload string
		marker  string
		count   int
	}{
		{"tool and user to Chat", RouteOpenAIResponsesViaOpenAIChatCompletions, request, `"data":"YQ=="`, 2},
		{"tool and user to Gemini", RouteOpenAIResponsesViaGeminiGenerateContent, request, `"data":"YQ=="`, 2},
		{"Gemini to Responses", RouteGeminiGenerateContentViaOpenAIResponses, `{"contents":[{"parts":[{"inlineData":{"mimeType":"audio/ogg"}}]}]}`, `"audio_url":"data:audio/ogg;base64,YQ=="`, 1},
		{"Chat to Responses", RouteOpenAIChatCompletionsViaOpenAIResponses, `{"stream":true,"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"format":"wav"}}]}]}`, `"audio_url":"data:audio/wav;base64,YQ=="`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &audioStore{Store: translatetest.Store{"a": []byte("a")}}
			translate := func(data any) *j.Object {
				p := audioPayload(t, tc.payload)
				if items, ok := p.Array("input"); ok {
					for i, k := range []string{"output", "content"} {
						parts, _ := items.At(i + 1).(*j.Object).Array(k)
						parts.At(0).(*j.Object).Set("audio_url", j.ConcatText("DATA:AuDio/WAV;rate=8;BASE64,", data))
					}
				} else if contents, ok := p.Array("contents"); ok {
					parts, _ := contents.At(0).(*j.Object).Array("parts")
					parts.At(0).(*j.Object).Field("inlineData").(*j.Object).Set("data", data)
				} else {
					parts, _ := p.Field("messages").(*j.Array).At(0).(*j.Object).Array("content")
					parts.At(0).(*j.Object).Field("input_audio").(*j.Object).Set("data", data)
				}
				trip, err := tc.route(t.Context(), p, composition.Options{FileStore: store})
				if err != nil {
					t.Fatal(err)
				}
				return trip.Target
			}
			want := common.JSONText(translate("YQ=="))
			if strings.Count(want, tc.marker) != tc.count {
				t.Fatal(want)
			}
			target := translate(j.NewText(j.BlobChunk(j.BlobRef{FileKey: "a", Encoding: j.BlobBase64Binary, RawByteLength: 1, TextByteLength: 4})))
			if !j.ContainsLazyText(target) || store.reads.Load() != 0 {
				t.Fatal("audio materialized during translation")
			}
			got, err := j.UnspillAll(t.Context(), target, store, nil)
			if err != nil || common.JSONText(got) != want {
				t.Fatalf("%v: %s, want %s", err, common.JSONText(got), want)
			}
		})
	}
}

func TestChatUnspillsOnlyAudio(t *testing.T) {
	p := audioPayload(t, `{"stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_image"},{"type":"input_audio"},{"type":"input_audio"}]}]}`)
	parts, _ := p.Field("input").(*j.Array).At(0).(*j.Object).Array("content")
	blob := j.BlobChunk(j.BlobRef{FileKey: "data", Encoding: j.BlobUTF8, RawByteLength: 5, TextByteLength: 5})
	for i, kind := range []string{"image/png", "audio/wav", "audio/mp3"} {
		key, _, _ := strings.Cut(kind, "/")
		parts.At(i).(*j.Object).Set(key+"_url", j.NewText(j.InlineChunk("data:"+kind+";base64,"), blob))
	}
	route := RouteOpenAIResponsesViaOpenAIChatCompletions
	if _, err := route(t.Context(), p, composition.Options{}); err == nil || err.Error() != "Cannot unspill LazyText without a fileStore" {
		t.Fatal(err)
	}
	store := &audioStore{Store: translatetest.Store{"data": []byte("YQ==\n")}}
	trip, err := route(t.Context(), p, composition.Options{FileStore: store})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := trip.Target.Field("messages").(*j.Array).At(0).(*j.Object).Array("content")
	if !j.ContainsLazyText(result.At(0)) || store.reads.Load() != 1 {
		t.Fatalf("reads=%d", store.reads.Load())
	}
	for _, v := range result.Items()[1:] {
		audio, _ := v.(*j.Object).Object("input_audio")
		if audio.Field("data") != "YQ==\n" {
			t.Fatal(audio.Field("data"))
		}
	}
}
