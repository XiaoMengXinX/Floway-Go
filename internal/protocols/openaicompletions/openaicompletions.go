// Package openaicompletions implements the wire protocol of the legacy OpenAI
// Completions API: decoding, reassembling and encoding its event stream.
//
// Payloads and events are *jsonx.Object values with the member names of the API.
package openaicompletions

import (
	"context"
	"iter"
	"maps"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// IsErrorEvent reports whether a stream event describes an error.
func IsErrorEvent(event jsonx.Value) bool {
	_, ok := common.OpenAIErrorPayloadMessage(event)
	return ok
}

// DecodeStream decodes the events of an upstream response and stops reading
// after an error or [DONE]. A stream without either is incomplete. The handling
// of ctx is described at [common.DecodeTargetStreamFrames].
func DecodeStream(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[*jsonx.Object, error] {
	return func(yield func(*jsonx.Object, error) bool) {
		decoded := common.DecodeTargetStreamFrames(ctx, frames, common.TargetStreamOptions{Protocol: "OpenAI Completions"})
		for frame, err := range decoded {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done || !yield(frame.Data, nil) || IsErrorEvent(frame.Data) {
				return
			}
		}
		yield(nil, openaicommon.CutOffError(ctx, "OpenAI Completions stream ended without a [DONE] sentinel."))
	}
}

// FrameToSSE encodes a frame for a client.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) common.SSEFrame {
	return openaicommon.UnnamedFrameToSSE(frame)
}

// choice is a choice that is being received.
type choice struct {
	text         common.TextAccumulator
	finishReason jsonx.Value
	logprobs     jsonx.Value // Undefined until seen
}

// Reassemble returns the response described by chunks. Members that it does not
// know are dropped. An error event is returned as a [*common.EventError].
func Reassemble(chunks iter.Seq2[*jsonx.Object, error]) (*jsonx.Object, error) {
	var envelope openaicommon.Envelope
	fingerprint, tier := jsonx.Undefined, jsonx.Undefined
	choices := map[int64]*choice{}
	for chunk, err := range chunks {
		if err != nil {
			return nil, err
		}
		if message, ok := common.OpenAIErrorPayloadMessage(chunk); ok {
			return nil, &common.EventError{Message: "Upstream OpenAI Completions SSE error: " + message, Event: chunk}
		}
		envelope.Accept(chunk)
		if fingerprint == jsonx.Undefined {
			fingerprint = chunk.Field("system_fingerprint")
		}
		if value := chunk.Field("service_tier"); value != jsonx.Undefined {
			tier = value
		}
		fragments, _ := chunk.Array("choices")
		for _, value := range fragments.All() {
			if err := acceptChoice(choices, value); err != nil {
				return nil, err
			}
		}
	}

	results := jsonx.NewArray()
	for _, index := range slices.Sorted(maps.Keys(choices)) {
		choice := choices[index]
		results.Append(jsonx.NewObject(
			jsonx.M("index", jsonx.Int(index)),
			jsonx.M("text", choice.text.String()),
			jsonx.M("finish_reason", choice.finishReason),
			jsonx.M("logprobs", choice.logprobs),
		))
	}
	result := envelope.Result("text_completion", results)
	result.Set("usage", envelope.Usage())
	result.Set("system_fingerprint", fingerprint)
	result.Set("service_tier", tier)
	return result, nil
}

func acceptChoice(choices map[int64]*choice, value jsonx.Value) error {
	fragment, err := common.ReadableObject(value, "index")
	if err != nil {
		return err
	}
	index, err := jsonx.RequireNonNegativeSafeInteger(fragment.Field("index"), "Completions choice index")
	if err != nil {
		return err
	}
	if choices[index] == nil {
		choices[index] = &choice{logprobs: jsonx.Undefined}
	}
	choice := choices[index]
	if value := fragment.Field("text"); value != jsonx.Undefined {
		text, err := common.ToString(value)
		if err != nil {
			return err
		}
		choice.text.Append(text)
	}
	if reason := fragment.Field("finish_reason"); jsvalue.Truthy(reason) {
		choice.finishReason = reason
	}
	if logprobs := fragment.Field("logprobs"); logprobs != jsonx.Undefined {
		choice.logprobs = accumulateLogprobs(choice.logprobs, logprobs)
	}
	return nil
}

// logprobArrayKeys are the lists in logprobs, which have an element per token.
var logprobArrayKeys = []string{"tokens", "token_logprobs", "top_logprobs", "text_offset"}

// The accumulator owns the token arrays. Copy each on first use.
func accumulateLogprobs(current, incoming jsonx.Value) jsonx.Value {
	if incoming == nil {
		if current == jsonx.Undefined {
			return nil
		}
		return current
	}
	fragment, ok := incoming.(*jsonx.Object)
	if !ok {
		return incoming
	}
	existing, _ := current.(*jsonx.Object)
	merged := existing.ShallowCopy()
	merged.Assign(fragment)
	for _, key := range logprobArrayKeys {
		left, okLeft := existing.Array(key)
		right, okRight := fragment.Array(key)
		if okLeft {
			left.Append(right.Items()...)
			merged.Set(key, left)
		} else if okRight {
			merged.Set(key, right.ShallowCopy())
		}
	}
	return merged
}
