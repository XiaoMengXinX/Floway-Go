package openaichatcompletions

import (
	"errors"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func dumpEvent(d *dump.DumpAccumulator, event *j.Object) {
	if d != nil {
		d.Frame(j.NewObject(j.M("type", "event"), j.M("event", event)))
	}
}

func streamFailure(err error) core.OperationResult {
	return common.ProtocolError(502, common.OpenAIInternalErrorPayload(err), nil)
}

func createCollector(_ core.ResponseHead, d *dump.DumpAccumulator) common.StreamCollector[*j.Object, *j.Object] {
	acc := wire.NewEventAccumulator()
	var failure error
	return common.StreamCollector[*j.Object, *j.Object]{
		Push: func(event *j.Object) error {
			dumpEvent(d, event)
			if failure != nil {
				return nil
			}
			if message, ok := protocol.OpenAIErrorPayloadMessage(event); ok {
				failure = errors.New("Upstream OpenAI Chat Completions SSE error: " + message)
				return nil
			}
			return acc.Accept(event)
		},
		Finish: func() (p.Result[*j.Object], error) {
			if failure != nil {
				if d != nil {
					if err := d.Failed(failure); err != nil {
						return p.Result[*j.Object]{}, err
					}
				}
				return p.Err[*j.Object](streamFailure(failure).Err), nil
			}
			value, err := acc.Result()
			return p.Ok(value), err
		},
	}
}

var CollectStreamStage = common.NewCollectStreamStage(op, common.CollectStreamOptions[*j.Object, *j.Object]{
	CreateCollector: createCollector, RenderStreamError: streamFailure,
})

var doneFrame = protocol.NewSSEFrame("[DONE]")

var EncodeResponseStage = common.NewEncodeInboundProtocolResponseStage(common.EncodeProtocolResponseOptions[*j.Object]{
	Name:  prefix + ":encode-protocol-response",
	Needs: p.Spec{includeUsage.Required()}, Consumes: p.Keys{includeUsage},
	WrapNonJSON: common.WrapNonJSONAPIError,
	CreateSSEHandlers: func(req p.Record, scope *p.StageScope) common.SSEStreamHandlers[*j.Object, *p.StageScope] {
		d := p.ServicesOf[*common.GatewayServices](scope).Dump
		include := includeUsage.Get(req)
		failed := false
		return common.SSEStreamHandlers[*j.Object, *p.StageScope]{
			PanicLogMessage: "Mid-stream panic while encoding OpenAI Chat Completions SSE response",
			OnEvent: func(event *j.Object, _ *p.StageScope) ([]protocol.SSEFrame, error) {
				dumpEvent(d, event)
				if wire.IsErrorEvent(event) {
					failed = true
					if d != nil {
						if err := d.Failed("Upstream SSE reported an error"); err != nil {
							return nil, err
						}
					}
				}
				frame, ok := wire.FrameToSSE(protocol.EventFrame(event), include)
				if !ok {
					return nil, nil
				}
				return []protocol.SSEFrame{frame}, nil
			},
			OnEOF: func(*p.StageScope) ([]protocol.SSEFrame, error) {
				if failed {
					return nil, nil
				}
				if d != nil {
					d.Frame(j.NewObject(j.M("type", "done")))
				}
				return []protocol.SSEFrame{doneFrame}, nil
			},
			OnError: func(err error, _ *p.StageScope) []protocol.SSEFrame {
				return []protocol.SSEFrame{common.EncodeOpenAISSEFailure(err, d)}
			},
		}
	},
})
