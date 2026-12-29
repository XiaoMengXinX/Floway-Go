package audio

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiaudio"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const sourceAPI = "/audio/transcriptions"

func audioDurationMeasurement(v any, label string) (shared.UsageMeasurement, error) {
	n, ok := jsonx.ReadFinite(v)
	if !ok || n < 0 {
		return shared.UsageMeasurement{}, fmt.Errorf("Audio transcription %s must be a finite non-negative number", label)
	}
	seconds, err := pricing.ParseDecimalString(v.(jsonx.Number).String(), label)
	if err != nil {
		return shared.UsageMeasurement{}, err
	}
	m := shared.RequestOnlyUsageMeasurement()
	m.Quantities.Set("input_audio_seconds", seconds)
	return m, nil
}

func requireTokenCount(v any, field string) (int64, error) {
	n, ok := jsonx.ReadSafeInteger(v)
	if !ok || n < 0 {
		return 0, fmt.Errorf("Audio transcription token usage.%s must be a non-negative safe integer", field)
	}
	return n, nil
}

// OpenAIAudioTranscriptionUsageMeasurement reads duration or token accounting from a transcript.
func OpenAIAudioTranscriptionUsageMeasurement(value any) (shared.UsageMeasurement, error) {
	body, _ := value.(*jsonx.Object)
	m := shared.RequestOnlyUsageMeasurement()
	if !body.Has("usage") {
		if body.Has("duration") {
			return audioDurationMeasurement(body.Field("duration"), "duration")
		}
		return m, nil
	}
	usage, ok := body.Object("usage")
	if !ok {
		return m, errors.New("Audio transcription usage must be an object")
	}
	switch usage.Field("type") {
	case "duration":
		return audioDurationMeasurement(usage.Field("seconds"), "duration usage.seconds")
	case "tokens":
	default:
		return m, nil
	}
	input, err := requireTokenCount(usage.Field("input_tokens"), "input_tokens")
	if err != nil {
		return m, err
	}
	output, err := requireTokenCount(usage.Field("output_tokens"), "output_tokens")
	if err != nil {
		return m, err
	}
	total, err := requireTokenCount(usage.Field("total_tokens"), "total_tokens")
	if err != nil {
		return m, err
	}
	if input+output != total {
		return m, errors.New("Audio transcription token usage.total_tokens must equal input_tokens plus output_tokens")
	}
	details, ok := usage.Object("input_token_details")
	if !ok && usage.Field("input_token_details") != jsonx.Undefined {
		return m, errors.New("Audio transcription token usage.input_token_details must be an object")
	}
	var text, audio int64
	if details.Has("text_tokens") {
		text, err = requireTokenCount(details.Field("text_tokens"), "input_token_details.text_tokens")
		if err != nil {
			return m, err
		}
	}
	if details.Has("audio_tokens") {
		audio, err = requireTokenCount(details.Field("audio_tokens"), "input_token_details.audio_tokens")
		if err != nil {
			return m, err
		}
	}
	if text+audio > input {
		return m, errors.New("Audio transcription token usage.input_token_details must not exceed input_tokens")
	}
	m.Quantities.Set("input_tokens", strconv.FormatInt(input-audio, 10))
	if details.Has("audio_tokens") {
		m.Quantities.Set("input_audio_tokens", strconv.FormatInt(audio, 10))
	}
	m.Quantities.Set("output_tokens", strconv.FormatInt(output, 10))
	return m, nil
}

func measure(value any) shared.UsageMeasurement {
	m, err := OpenAIAudioTranscriptionUsageMeasurement(value)
	if err == nil {
		return m
	}
	fmt.Fprintln(os.Stderr, "audio-transcription: invalid usage in 2xx upstream response for "+sourceAPI+"; usage row will be request-only", err)
	return shared.RequestOnlyUsageMeasurement()
}

func extractFromError(e *core.OperationError, c common.MeteringUsageContext) ([]common.UsageEntry, error) {
	if e.Kind == core.FailureTransport && c.Head != nil && c.Head.Status >= 200 && c.Head.Status < 300 {
		return []common.UsageEntry{common.RequestOnlyUsageEntry(c.Identity)}, nil
	}
	return nil, nil
}

func extractFromResult(v any, c common.MeteringUsageContext) ([]common.UsageEntry, error) {
	contentType, _, err := c.Head.Headers.Get("content-type")
	if err != nil {
		return nil, err
	}
	entry := common.RequestOnlyUsageEntry(c.Identity)
	if protocol.IsJSONMediaType(contentType) {
		body := v.(protocol.BufferedHTTPBody)
		if body.Kind == protocol.BodyJSON {
			entry.UsageMeasurement = measure(body.Value)
		} else {
			fmt.Fprintf(os.Stderr, "audio-transcription: failed to parse 2xx upstream body for %s; usage row will be request-only expected JSON body, received %s\n", sourceAPI, body.Kind)
		}
	}
	return []common.UsageEntry{entry}, nil
}

type accumulator struct{ entry common.UsageEntry }

func newAccumulator(c common.MeteringStreamUsageContext) (common.StreamUsageAccumulator, error) {
	return &accumulator{common.UsageEntry{Identity: c.Identity}}, nil
}

func (a *accumulator) Observe(value any) error {
	event := value.(openaiaudio.StreamItem).Event
	if openaiaudio.IsDoneEvent(event) {
		a.entry.UsageMeasurement = measure(event)
	}
	return nil
}

func (a *accumulator) Finish(s common.StreamUsageCompletionStatus) ([]common.UsageEntry, error) {
	if a.entry.Quantities != nil {
		return []common.UsageEntry{a.entry}, nil
	}
	if s.CompletedNormally || (!s.Aborted && !s.Panicked) {
		return []common.UsageEntry{common.RequestOnlyUsageEntry(a.entry.Identity)}, nil
	}
	return nil, nil
}

var OpenAIAudioTranscriptionsUsageOptions = common.MeteringUsageOptions{ExtractFromError: extractFromError, ExtractFromResult: extractFromResult, CreateStreamAccumulator: newAccumulator}
