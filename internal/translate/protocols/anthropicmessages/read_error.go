package anthropicmessages

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

func unwrapError(envelope *jsonx.Object) shared.ErrorEnvelope {
	if envelope.Field("type") == "error" {
		return shared.UnwrapErrorEnvelope(envelope, "type")
	}
	return shared.UnwrapErrorEnvelope(envelope)
}

func readErrorBody(body jsonx.Value) (*jsonx.Object, bool) {
	envelope, ok := body.(*jsonx.Object)
	if !ok {
		return nil, false
	}
	return shared.ExtractStandardError(unwrapError(envelope), true)
}

func readErrorEvent(event *jsonx.Object) *jsonx.Object {
	return shared.ErrorFromStandardWire(unwrapError(event))
}
