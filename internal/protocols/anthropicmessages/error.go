package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// IsErrorBody reports whether value is an error response, which has the same
// form as an error event: {"type": "error", "error": {"type", "message"}}.
func IsErrorBody(value jsonx.Value) bool {
	body, _ := value.(*jsonx.Object)
	kind, _ := body.String("type")
	detail, _ := body.Object("error")
	_, hasType := detail.String("type")
	_, hasMessage := detail.String("message")
	return kind == "error" && hasType && hasMessage
}

// DecodeError returns the value of a JSON body that is an error response.
func DecodeError(body common.BufferedHTTPBody) (*jsonx.Object, bool) {
	if body.Kind != common.BodyJSON || !IsErrorBody(body.Value) {
		return nil, false
	}
	return body.Value.(*jsonx.Object), true
}
