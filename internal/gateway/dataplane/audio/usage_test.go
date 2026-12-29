package audio

import (
	"strconv"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
)

func TestConcurrentTranscriptionUsage(t *testing.T) {
	for _, seconds := range []int64{0, 1, 37} {
		value := strconv.FormatInt(seconds, 10)
		t.Run(value, func(t *testing.T) {
			identity := contracts.MeteredModelIdentity{Model: "model-" + value, Upstream: "audio"}
			acc, err := OpenAIAudioTranscriptionsUsageOptions.CreateStreamAccumulator(common.MeteringStreamUsageContext{Identity: identity})
			if err != nil {
				t.Fatal(err)
			}
			done := jsonx.NewObject(jsonx.M("type", "transcript.text.done"), jsonx.M("text", "ok"), jsonx.M("duration", jsonx.Int(seconds)))
			if err := acc.Observe(openaiaudio.StreamItem{Event: done}); err != nil {
				t.Fatal(err)
			}
			t.Parallel()
			entries, err := acc.Finish(common.StreamUsageCompletionStatus{Aborted: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Identity != identity || entries[0].Quantities.Field("input_audio_seconds") != value {
				t.Fatalf("expected %s seconds for %s, got %+v", value, identity.Model, entries)
			}
		})
	}
}
