package anthropicmessages

import (
	"context"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func object(v any) *j.Object                      { o, _ := v.(*j.Object); return o }
func array(v any) *j.Array                        { a, _ := v.(*j.Array); return a }
func str(o *j.Object, k string) string            { s, _ := o.String(k); return s }
func child(o *j.Object, k string) *j.Object       { v, _ := o.Object(k); return v }
func with(o *j.Object, k string, v any) *j.Object { out := o.ShallowCopy(); out.Set(k, v); return out }
func present(v any) bool                          { return v != nil && v != j.Undefined }

type parsedRequest struct {
	model   string
	stream  bool
	payload *j.Object
	beta    []string
	headers p.Headers
}

func bodyBetaRejection(o *j.Object) *j.Object {
	for _, k := range []string{"anthropic_beta", "betas"} {
		if o.Has(k) {
			msg := fmt.Sprintf("%s in the Anthropic Messages request body is not supported; send Anthropic beta flags with the anthropic-beta HTTP header.", k)
			return j.NewObject(j.M("error", j.NewObject(j.M("message", msg), j.M("type", invalidRequest), j.M("param", k))))
		}
	}
	return nil
}

func parseBody(body protocol.HTTPRequestBody, h p.Headers) (parsedRequest, *j.Object, error) {
	o := object(body.Value)
	if body.Kind != protocol.BodyJSON {
		return parsedRequest{}, errorBody(invalidRequest, "Request body must be valid JSON.", nil), nil
	}
	if o == nil {
		return parsedRequest{}, errorBody(invalidRequest, "Request body must be a JSON object.", nil), nil
	}
	if rejection := bodyBetaRejection(o); rejection != nil {
		return parsedRequest{}, rejection, nil
	}
	id := str(o, "model")
	if id == "" {
		return parsedRequest{}, errorBody(invalidRequest, "Request body must include a model string.", nil), nil
	}
	beta, err := h.GetAll("anthropic-beta")
	if err != nil {
		return parsedRequest{}, nil, err
	}
	return parsedRequest{
		model: id, stream: o.Field("stream") == true, payload: with(o, "model", j.Undefined),
		beta: wire.ParseBetaHeader(strings.Join(beta, ",")), headers: h.Without("anthropic-beta"),
	}, nil, nil
}

func parseStage(op core.ProtocolOp) *p.Step {
	provides := common.GatewayCoreRequest.With(core.AnthropicBeta.Required())
	if op == core.AnthropicMessages {
		provides = provides.With(common.Stream.Required())
	}
	consumed := p.Keys{common.InboundHTTPURL, common.InboundHTTPMethod, common.InboundHTTPBody}
	return p.MustStep(p.StepDef{
		Name:         "gateway:" + op.Slug() + ":parse-http",
		Request:      p.Edge{Needs: common.InboundHTTPRequest, Consumes: consumed, Provides: provides},
		ShortCircuit: common.InboundHTTPResponse,
		Execute: func(_ context.Context, req p.Record, s *p.StepScope) (p.Record, error) {
			r, bad, err := parseBody(common.InboundHTTPBody.Get(req), core.InboundHTTPHeaders.Get(req))
			if err != nil {
				return p.Record{}, err
			}
			if bad != nil {
				if d := p.ServicesOf[*common.GatewayServices](s).Dump; d != nil {
					d.Error("gateway")
				}
				return common.JSONErrorHTTPResponse(400, bad, nil), nil
			}
			req = req.Without(consumed...).With(core.InboundHTTPHeaders.Of(r.headers), common.ModelID.Of(r.model), core.ObjectPayload.Of(r.payload), core.AnthropicBeta.Of(r.beta))
			if op == core.AnthropicMessages {
				req = req.With(common.Stream.Of(r.stream))
			}
			return s.Next(req).Wait()
		}})
}
