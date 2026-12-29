package core

import (
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const malformedFrame = "Malformed upstream OpenAI Responses WebSocket "

// upstreamResponseID returns event.response.id, or "".
func upstreamResponseID(event *jsonx.Object) string {
	response, _ := event.Object("response")
	id, _ := response.String("id")
	return id
}

// frameError is a frame that is not a JSON object. Cause is nil if it is JSON.
type frameError struct {
	message string
	cause   error
}

func (e *frameError) Error() string { return e.message }

func parseJSONObjectFrame(text string) (*jsonx.Object, *frameError) {
	value, err := jsonx.Parse(text)
	if err != nil {
		return nil, &frameError{malformedFrame + "JSON: " + text, err}
	}
	if object, ok := value.(*jsonx.Object); ok {
		return object, nil
	}
	return nil, &frameError{message: malformedFrame + "JSON: expected JSON object"}
}

var handshakeHeaders = []string{
	"connection", "content-encoding", "content-length", "content-type", "keep-alive", "sec-websocket-accept",
	"sec-websocket-extensions", "sec-websocket-protocol", "transfer-encoding", "upgrade",
}

// firstTurnHeaders returns the headers of a handshake that say something about
// the response, such as quotas.
func firstTurnHeaders(lines []httpx.HeaderLine) pipeline.Headers {
	return headersFromLines(lines).Filter(func(header pipeline.Header) bool {
		return !slices.Contains(handshakeHeaders, strings.ToLower(header.Name))
	})
}

// headersFromJSON reads headers that are the members of an object.
func headersFromJSON(value jsonx.Value) pipeline.Headers {
	object, _ := value.(*jsonx.Object)
	headers := pipeline.Headers{}
	for name, value := range object.All() {
		switch value := value.(type) {
		case string, bool, jsonx.Number:
			headers = append(headers, pipeline.Plain(name, common.StringOf(value)))
		case *jsonx.Array:
			for _, item := range value.All() {
				if text, ok := item.(string); ok {
					headers = append(headers, pipeline.Plain(name, text))
				}
			}
		}
	}
	return headers
}

func statusFromErrorCode(code string) int {
	switch code {
	case "previous_response_not_found", "websocket_connection_limit_reached", "websocket_message_too_large",
		"invalid_request_error", "unsupported_parameter":
		return 400
	case "rate_limit_exceeded":
		return 429
	}
	return 500
}

// errorFrameHead returns the head of the HTTP response that corresponds to an
// error event sent instead of a response.
func errorFrameHead(event *jsonx.Object) ResponseHead {
	details, _ := event.Object("error")
	code, ok := details.String("code")
	if !ok {
		code, _ = event.String("code")
	}
	status, ok := jsonx.ReadSafeInteger(event.Field("status"))
	if !ok {
		status, _ = jsonx.ReadSafeInteger(event.Field("status_code"))
	}
	if status < 400 || status > 599 {
		status = int64(statusFromErrorCode(code))
	}
	headers := append(headersFromJSON(event.Field("headers")), headersFromJSON(details.Field("headers"))...)
	return ResponseHead{int(status), headers.With(pipeline.Plain("content-type", "application/json"))}
}
