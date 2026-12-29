package claudecode

import (
	"context"
	"iter"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

const (
	diagnosticFrameLimit = 3
	diagnosticDataChars  = 256
)

func truncate(s string, limit int) string {
	if _, tail := j.CutUTF16(s, limit); tail != "" {
		head, _ := j.CutUTF16(s, limit-3)
		return head + "..."
	}
	return s
}

func oneLineError(err error) string {
	return truncate(strings.Join(strings.FieldsFunc(err.Error(), j.IsSpace), " "), 512)
}

func formatStreamError(err error) string {
	if stream, ok := err.(*common.StreamError); ok {
		if stream.Kind == common.StreamAborted {
			return "aborted"
		}
		if stream.Kind == common.StreamTransport {
			if cause, ok := stream.Cause.(*c.TransportFailure); ok && cause.Kind == c.FailureAborted {
				return "aborted"
			}
		}
	}
	return oneLineError(err)
}

func DecodeMessagesStream(req c.DecodeRequest, head c.ResponseHead) func(context.Context, iter.Seq2[common.SSEFrame, error]) iter.Seq2[*j.Object, error] {
	model := req.Model.Field("upstreamModelId")
	header := func(name string) any {
		if v, ok, _ := head.Headers.Get(name); ok {
			return v
		}
		return nil
	}
	requestID, ray, trace := header("request-id"), header("cf-ray"), header("traceresponse")
	return func(ctx context.Context, frames iter.Seq2[common.SSEFrame, error]) iter.Seq2[*j.Object, error] {
		return func(yield func(*j.Object, error) bool) {
			var count int64
			var terminal, failure any
			recent := make([]any, 0, diagnosticFrameLimit)
			observe := func(f common.SSEFrame) error {
				count++
				event := f.Event
				if event == j.Undefined {
					event = nil
				}
				if len(recent) == diagnosticFrameLimit {
					copy(recent, recent[1:])
					recent = recent[:len(recent)-1]
				}
				recent = append(recent, j.NewObject(j.M("event", event), j.M("data", truncate(f.Data, diagnosticDataChars))))
				return nil
			}
			for item, err := range anthropicmessages.DecodeStream(ctx, frames, observe) {
				if err != nil {
					failure = formatStreamError(err)
					yield(nil, err)
					break
				}
				if kind := item.Field("type"); kind == "message_stop" || kind == "error" {
					terminal = kind
				}
				if !yield(item, nil) {
					break
				}
			}
			if ctx.Err() == nil && (terminal == nil || failure != nil) {
				LogWarn("claude_code_messages_stream_incomplete", j.NewObject(j.M("model", model), j.M("request_id", requestID), j.M("cf_ray", ray),
					j.M("trace_response", trace), j.M("raw_sse_frames", j.Int(count)), j.M("terminal_event", terminal), j.M("error", failure), j.M("last_sse_frames", common.JSONText(j.NewArray(recent...)))))
			}
		}
	}
}
