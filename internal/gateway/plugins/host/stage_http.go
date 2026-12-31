package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var outboundHTTPResponse = p.NewKey[p.Result[core.RawResponse]]("outbound.http.response")

// SDK stages are opaque handles. Expand them during composition so only the
// native decoder sees the intermediate framed response.
type httpStage struct {
	p.Stage
	stages []p.Stage
}

func responseKey(from, to p.Key[p.Result[core.RawResponse]]) *p.Step {
	return p.MustStep(p.StepDef{
		Name:     "upstream:" + to.Name(),
		Response: p.Edge{Needs: p.Spec{from.Required()}, Consumes: p.Keys{from}, Provides: p.Spec{to.Required()}},
		Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
			out, err := scope.Next(req).Wait()
			if err != nil {
				return p.Record{}, err
			}
			renamed := out.Without(from).With(to.Of(from.Get(out)))
			if to == outboundHTTPResponse {
				// The SDK exposes the response before the optional dial timestamp.
				return renamed.Project(p.Spec{to.Required(), core.DialStartedAt.Optional()}), nil
			}
			return renamed, nil
		},
	})
}

var sendHTTP = &httpStage{core.SendHTTPStage, []p.Stage{responseKey(core.OutboundHTTPRaw, outboundHTTPResponse), core.SendHTTPStage}}

func decodeHTTP(reader, decoder *p.Step) *httpStage {
	return &httpStage{decoder, []p.Stage{decoder, reader, responseKey(outboundHTTPResponse, core.OutboundHTTPRaw)}}
}

func streamContext(decoder *Function, scope *p.StageScope, req core.DecodeRequest, head core.ResponseHead) (*jsonx.Object, error) {
	if ref, ok := req.Record.Origin().(*Reference); ok && ref.realm == decoder.realm {
		return object("req", ref, "head", headObject(head)), nil
	}
	value, err := stagePluginValue(req.Record, stageRecordMode(scope))
	if err != nil {
		return nil, err
	}
	return object("req", value, "head", headObject(head)), nil
}

func protocolDecoder(op core.ProtocolOp, o *jsonx.Object) *httpStage {
	name, set := o.Field("name").(string)
	options := core.DecodeResponseOptions{Name: name, NameSet: set}
	if stream, ok := o.Field("stream").(*Function); ok {
		options.Stream = core.NewScopedStreamDecoder(func(scope *p.StageScope, req core.DecodeRequest, head core.ResponseHead, frames p.Stream[common.SSEFrame]) (any, error) {
			input, err := streamContext(stream, scope, req, head)
			if err != nil {
				return nil, err
			}
			return CallSync(context.WithoutCancel(scope.Context()), stream, jsonx.Undefined, input, stageScope(scope), frames)
		})
	}
	if raw, ok := o.Field("rawStream").(*Function); ok {
		options.RawStream = func(scope *p.StageScope, req core.DecodeRequest, head core.ResponseHead, body *p.Stream[[]byte]) (core.OperationResult, error) {
			var source any
			if body != nil {
				source = *body
			}
			input, err := streamContext(raw, scope, req, head)
			if err != nil {
				return core.OperationResult{}, err
			}
			v, err := Call(context.WithoutCancel(scope.Context()), raw, jsonx.Undefined, input, stageScope(scope), source)
			if err != nil {
				return core.OperationResult{}, err
			}
			result := asObject(v)
			if result.Field("ok") != true {
				return operationResult(result, op), nil
			}
			return core.OperationOK(head, result.Field("value")), nil
		}
	}
	return decodeHTTP(options.ReadStage(op), core.NewDecodeProtocolResponseStage(op, options))
}

func responsesDecoder(o *jsonx.Object) *httpStage {
	name, set := o.Field("name").(string)
	options := core.DecodeOpenAIResponsesOptions{Name: name, NameSet: set}
	if compact, ok := o.Field("compact").(*Function); ok {
		options.Compact = func(body common.BufferedHTTPBody, req core.DecodeRequest, head core.ResponseHead) (jsonx.Value, error) {
			var source any = object("model", req.Model)
			if ref, ok := req.Record.Origin().(*Reference); ok && ref.realm == compact.realm {
				source = ref
			}
			v, err := CallSync(context.Background(), compact, jsonx.Undefined, bodyValue(body), source, req.Payload, headObject(head))
			if err != nil {
				return nil, err
			}
			result := asObject(v)
			if result.Field("ok") != true {
				return nil, operationResult(result, core.OpenAIResponses).Err
			}
			return result.Field("value"), nil
		}
	}
	return decodeHTTP(core.ReadHTTPResponseStageFor(core.OpenAIResponses), core.NewDecodeOpenAIResponsesStage(options))
}
