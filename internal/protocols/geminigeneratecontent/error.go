package geminigeneratecontent

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

// IsErrorEvent reports whether a stream event has an error object.
func IsErrorEvent(event *jsonx.Object) bool {
	_, ok := event.Object("error")
	return ok
}

// DecodeError returns the value of a JSON body that is an error response. The
// streaming endpoint wraps it in an array of one element, which is removed.
func DecodeError(body common.BufferedHTTPBody) (*jsonx.Object, bool) {
	if body.Kind != common.BodyJSON {
		return nil, false
	}
	value := body.Value
	if array, ok := value.(*jsonx.Array); ok && array.Len() == 1 {
		value = array.At(0)
	}
	if !isErrorResponse(value) {
		return nil, false
	}
	return value.(*jsonx.Object), true
}

func isErrorResponse(value jsonx.Value) bool {
	response, _ := value.(*jsonx.Object)
	detail, _ := response.Object("error")
	_, hasCode := detail.Number("code")
	_, hasMessage := detail.String("message")
	_, hasStatus := detail.String("status")
	return hasCode && hasMessage && hasStatus
}
