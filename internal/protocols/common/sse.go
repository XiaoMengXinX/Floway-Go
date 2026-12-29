package common

import (
	"errors"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
)

// SSEFrameType distinguishes the kinds of [SSEFrame].
type SSEFrameType string

const (
	SSEEvent   SSEFrameType = "sse"
	SSERaw     SSEFrameType = "sse-raw"     // a payload without SSE field framing
	SSEComment SSEFrameType = "sse-comment" // only written, never read
)

// SSEFrame is one block of an event stream.
type SSEFrame struct {
	Type  SSEFrameType
	Event jsonx.Value // event name, normally a string; Undefined if absent
	Data  string      // payload, or the text of a comment
}

// NewSSEFrame returns an event frame without a name.
func NewSSEFrame(data string) SSEFrame { return NewNamedSSEFrame(data, jsonx.Undefined) }

// NewNamedSSEFrame returns an event frame whose name is the type member of a wire
// event, which can be any value, or Undefined.
func NewNamedSSEFrame(data string, event jsonx.Value) SSEFrame {
	return SSEFrame{Type: SSEEvent, Event: event, Data: data}
}

// NewSSERawFrame returns a frame that is written as data alone.
func NewSSERawFrame(data string) SSEFrame {
	return SSEFrame{Type: SSERaw, Event: jsonx.Undefined, Data: data}
}

// NewSSECommentFrame returns a comment frame.
func NewSSECommentFrame(comment string) SSEFrame {
	return SSEFrame{Type: SSEComment, Event: jsonx.Undefined, Data: comment}
}

// ProtocolFrame is an event of a protocol stream or its end marker.
type ProtocolFrame[T any] struct {
	Event T
	Done  bool
}

// EventFrame wraps an event.
func EventFrame[T any](event T) ProtocolFrame[T] { return ProtocolFrame[T]{Event: event} }

// DoneFrame returns the end marker.
func DoneFrame[T any]() ProtocolFrame[T] { return ProtocolFrame[T]{Done: true} }

var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// Serialize returns the text of the frame as written to a response. An event name
// that counts as false is left out, and others are converted to strings.
func (f SSEFrame) Serialize() (string, error) {
	var out strings.Builder
	prefix := "data: "
	switch f.Type {
	case SSERaw:
		return f.Data, nil
	case SSEComment:
		prefix = ": "
	default:
		if jsvalue.Truthy(f.Event) {
			name, err := ToString(f.Event)
			if err != nil {
				return "", err
			}
			if strings.ContainsAny(name, "\r\n") {
				return "", errors.New("SSE event name cannot contain CR or LF")
			}
			out.WriteString("event: " + name + "\n")
		}
	}
	if !strings.Contains(f.Data, "\r") && !strings.Contains(f.Data, "\n") {
		return out.String() + prefix + f.Data + "\n\n", nil
	}
	for line := range strings.SplitSeq(lineBreaks.Replace(f.Data), "\n") {
		out.WriteString(prefix)
		out.WriteString(line)
		out.WriteByte('\n')
	}
	out.WriteByte('\n')
	return out.String(), nil
}
