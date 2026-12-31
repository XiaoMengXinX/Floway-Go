package audio

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image/mediatest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestUsage(t *testing.T) {
	for _, name := range []string{"openaiAudioTranscriptionUsageMeasurement", "openaiAudioTranscriptionsUsageOptions.extractFromError", "openaiAudioTranscriptionsUsageOptions.createStreamAccumulator"} {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", testvec.Options{}, func(c *testvec.Case) {
			if name == "openaiAudioTranscriptionUsageMeasurement" {
				m, err := OpenAIAudioTranscriptionUsageMeasurement(c.JSArg(0))
				c.Check(mediatest.Obj("quantities", m.Quantities), err)
			} else {
				mediatest.Usage(c, OpenAIAudioTranscriptionsUsageOptions)
			}
		})
	}
}

func TestRoute(t *testing.T) {
	scenario := mediatest.Scenario(mediatest.Routes{"openaiAudioSpeech": OpenAIAudioSpeechRoute, "openaiAudioTranscriptions": OpenAIAudioTranscriptionsRoute})
	for _, file := range []string{"scenario-openaiAudioSpeech", "scenario-openaiAudioTranscriptions", "scenario-shared"} {
		testvec.RunFile(t, "testdata/vectors/"+file+".json", mediatest.Options, scenario)
	}
}
