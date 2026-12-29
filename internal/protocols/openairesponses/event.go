package openairesponses

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaicommon"
)

// IsTerminalEvent reports whether event carries the final response. An error
// event does not: a failed response follows it.
func IsTerminalEvent(event *jsonx.Object) bool {
	switch kind, _ := event.String("type"); kind {
	case "response.completed", "response.incomplete", "response.failed":
		return true
	}
	return false
}

// IsStreamEvent reports whether value is an object with a type.
func IsStreamEvent(value jsonx.Value) bool {
	event, _ := value.(*jsonx.Object)
	kind, _ := event.String("type")
	return kind != ""
}

// IsErrorEvent reports whether value is an error event that has a message,
// either itself or in its error member.
func IsErrorEvent(value jsonx.Value) bool {
	event, _ := value.(*jsonx.Object)
	kind, _ := event.String("type")
	return kind == "error" && (hasMessage(event) || common.IsOpenAIErrorBody(event))
}

// IsErrorBody reports whether value is the body of an error response, which has
// either OpenAI's usual form or that of an error event.
func IsErrorBody(value jsonx.Value) bool {
	body, _ := value.(*jsonx.Object)
	kind, _ := body.String("type")
	return common.IsOpenAIErrorBody(value) || kind == "error" && hasMessage(body)
}

func hasMessage(object *jsonx.Object) bool {
	_, ok := object.String("message")
	return ok
}

// DecodeError returns the value of a JSON body that is an error response.
func DecodeError(body common.BufferedHTTPBody) (*jsonx.Object, bool) {
	if body.Kind != common.BodyJSON || !IsErrorBody(body.Value) {
		return nil, false
	}
	return body.Value.(*jsonx.Object), true
}

// FrameToSSE encodes a frame for a client.
func FrameToSSE(frame common.ProtocolFrame[*jsonx.Object]) common.SSEFrame {
	return openaicommon.FrameToSSE(frame)
}
