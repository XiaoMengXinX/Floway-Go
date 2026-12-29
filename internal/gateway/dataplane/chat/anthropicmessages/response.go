package anthropicmessages

import (
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func dumpFrame(d *dump.DumpAccumulator, e *j.Object) {
	if d != nil {
		d.Frame(j.NewObject(j.M("type", "event"), j.M("event", e)))
	}
}

func streamFailure(err error) core.OperationResult {
	return common.ProtocolError(502, internalPayload(shared.ToInternalDebugError(err)), nil)
}

func newCollector(head core.ResponseHead, d *dump.DumpAccumulator) common.StreamCollector[*j.Object, *j.Object] {
	a := wire.NewEventAccumulator()
	var terminal *j.Object
	return common.StreamCollector[*j.Object, *j.Object]{
		Push: func(e *j.Object) error {
			dumpFrame(d, e)
			if terminal != nil {
				return nil
			}
			switch e.Field("type") {
			case "error":
				terminal = e
				return nil
			case "message_stop":
				terminal = e
			}
			return a.Accept(e)
		},
		Finish: func() (p.Result[*j.Object], error) {
			if terminal.Field("type") == "message_stop" {
				result, err := a.Result()
				return p.Ok(result), err
			}
			var cause error
			if terminal == nil {
				cause = errors.New(wire.MissingTerminalMessage)
			} else {
				detail := child(terminal, "error")
				cause = fmt.Errorf("%s: %s", str(detail, "type"), str(detail, "message"))
			}
			if d != nil {
				if err := d.Failed(cause); err != nil {
					return p.Result[*j.Object]{}, err
				}
			}
			if terminal == nil {
				return p.Err[*j.Object](streamFailure(cause).Err), nil
			}
			return p.Err[*j.Object](common.ProtocolError(errorStatus(terminal), terminal, head.Headers).Err), nil
		}}
}

var collectStage = common.NewCollectStreamStage(core.AnthropicMessages, common.CollectStreamOptions[*j.Object, *j.Object]{CreateCollector: newCollector, RenderStreamError: streamFailure})

var keepAlive = protocol.NewNamedSSEFrame(protocol.JSONText(j.NewObject(j.M("type", "ping"))), "ping")

func encodeSSEFailure(err error, d *dump.DumpAccumulator) protocol.SSEFrame {
	e := internalPayload(shared.ToInternalDebugError(err))
	child(e, "error").Set("type", "api_error")
	dumpFrame(d, e)
	return protocol.NewNamedSSEFrame(protocol.JSONText(e), "error")
}

var encodeStage = common.NewEncodeInboundProtocolResponseStage(common.EncodeProtocolResponseOptions[*j.Object]{
	Name: "gateway:anthropic-messages:encode-protocol-response", WrapNonJSON: wrapNonJSON, KeepAliveFrame: &keepAlive,
	CreateSSEHandlers: func(_ p.Record, s *p.StageScope) common.SSEStreamHandlers[*j.Object, *p.StageScope] {
		d := p.ServicesOf[*common.GatewayServices](s).Dump
		return common.SSEStreamHandlers[*j.Object, *p.StageScope]{
			PanicLogMessage: "Mid-stream panic while encoding Anthropic Messages SSE response",
			OnEvent: func(e *j.Object, _ *p.StageScope) ([]protocol.SSEFrame, error) {
				dumpFrame(d, e)
				if e.Field("type") == "error" && d != nil {
					if err := d.Failed("Upstream SSE reported an error"); err != nil {
						return nil, err
					}
				}
				frame, ok := wire.FrameToSSE(protocol.EventFrame(e))
				if !ok {
					return nil, nil
				}
				return []protocol.SSEFrame{frame}, nil
			},
			OnError: func(err error, _ *p.StageScope) []protocol.SSEFrame {
				return []protocol.SSEFrame{encodeSSEFailure(err, d)}
			},
		}
	}})

func stampEvent(event *j.Object, id string) *j.Object {
	if event.Field("type") != "message_start" {
		return event
	}
	return with(event, "message", with(child(event, "message"), "id", id))
}
