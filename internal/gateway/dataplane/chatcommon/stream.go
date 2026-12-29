package chatcommon

import (
	"context"
	"errors"
	"regexp"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/lowering"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

type EventStream = p.Stream[*j.Object]

func RestoreLoweredStream[S p.ProducerScope[S]](scope S, stream EventStream, restorer lowering.StreamRestorer) (EventStream, error) {
	return p.NewStream(scope, p.StreamOptions{MoveResources: []p.Resource{stream}}, func(_ context.Context, producer S, yield p.Yield[*j.Object]) error {
		reader, err := stream.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			if item.Err != nil {
				yield(item)
				return nil
			}
			events, err := restorer.Push(item.Value)
			if err != nil {
				return err
			}
			for _, e := range events {
				if e == item.Value {
					yield(item)
				} else {
					yield.Ok(e)
				}
			}
		}
		for _, e := range restorer.Flush() {
			yield.Ok(e)
		}
		return nil
	})
}

const boundary = `[\t-\r\p{Zs}\x{2028}\x{2029}\x{FEFF}]`

var serializedUserAgent = regexp.MustCompile(`(?:^|` + boundary + `)(?:ai-sdk-anthropic/4\.0\.71|Anthropic/JS 0\.131\.0)(?:` + boundary + `|$)`)

func ShouldSerializeStreamItems(mode string, protocol core.ProtocolOp, userAgent *string) bool {
	return mode == "always" || protocol == core.AnthropicMessages && userAgent != nil && serializedUserAgent.MatchString(*userAgent)
}

type itemEvent struct {
	index int64
	kind  string
}

func describeItem(e *j.Object, op core.ProtocolOp) (itemEvent, bool) {
	kind := text(e, "type")
	if op == core.AnthropicMessages {
		i, ok := j.ReadSafeInteger(e.Field("index"))
		switch kind {
		case "content_block_start":
			return itemEvent{i, "start"}, ok
		case "content_block_delta":
			return itemEvent{i, "delta"}, ok
		case "content_block_stop":
			return itemEvent{i, "end"}, ok
		}
		return itemEvent{}, false
	}
	i, ok := j.ReadSafeInteger(e.Field("output_index"))
	switch kind {
	case "response.output_item.added":
		return itemEvent{i, "start"}, ok
	case "response.output_item.done":
		return itemEvent{i, "end"}, ok
	}
	return itemEvent{i, "delta"}, ok
}

func SerializeAnthropicMessagesStream[S p.ProducerScope[S]](scope S, source EventStream) (EventStream, error) {
	return serializeStreamItems(scope, source, core.AnthropicMessages)
}

func SerializeOpenAIResponsesStream[S p.ProducerScope[S]](scope S, source EventStream) (EventStream, error) {
	return serializeStreamItems(scope, source, core.OpenAIResponses)
}

func serializeStreamItems[S p.ProducerScope[S]](scope S, source EventStream, op core.ProtocolOp) (EventStream, error) {
	return p.NewStream(scope, p.StreamOptions{MoveResources: []p.Resource{source}}, func(ctx context.Context, producer S, yield p.Yield[*j.Object]) error {
		reader, err := source.Open(producer)
		if err != nil {
			return err
		}
		defer reader.Discard()
		var current, sequence int64
		var open, terminated bool
		var buffered []*j.Object
		emit := func(e *j.Object) {
			if op == core.OpenAIResponses {
				if n, ok := j.ReadSafeInteger(e.Field("sequence_number")); !ok || n != sequence {
					e = e.ShallowCopy()
					e.Set("sequence_number", j.Int(sequence))
				}
				sequence++
			}
			yield.Ok(e)
		}
		for item, err := range reader.All() {
			if err != nil {
				return err
			}
			if item.Err != nil {
				if !terminated {
					yield(item)
				}
				return nil
			}
			if terminated {
				continue
			}
			// Replay a closed item's backlog before resuming its enclosing batch.
			stack := [][]*j.Object{{item.Value}}
			for len(stack) > 0 {
				top := len(stack) - 1
				batch := stack[top]
				e := batch[0]
				if len(batch) == 1 {
					stack = stack[:top]
				} else {
					stack[top] = batch[1:]
				}
				if kind := text(e, "type"); kind == "error" || op == core.OpenAIResponses && kind == "response.failed" {
					buffered = nil
					terminated = true
					emit(e)
					break
				}
				desc, known := describeItem(e, op)
				if open && ((known && desc.index != current) || (!known && len(buffered) > 0)) {
					buffered = append(buffered, e)
					continue
				}
				if known && desc.kind == "start" {
					current, open = desc.index, true
				}
				emit(e)
				if known && desc.kind == "end" {
					open = false
					if len(buffered) > 0 {
						stack = append(stack, buffered)
						buffered = nil
					}
				}
			}
		}
		if ctx.Err() == nil && !terminated && len(buffered) > 0 {
			return errors.New("Cannot serialize an interleaved stream whose active item never closed")
		}
		return nil
	})
}
