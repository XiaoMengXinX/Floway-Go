package core_test

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func scenarioPipeline(name string, options *jsonx.Object) (*pipeline.Pipeline, error) {
	def := pipeline.PipelineDef{Name: name, Spaces: []*pipeline.Space{core.UpstreamSpace}, Response: core.OperationResponseSpec}
	if name == "raw" || name == "framed" {
		def.Request = pipeline.Spec{core.Upstream.Required(), core.OutboundHTTPURL.Required(), core.OutboundHTTPMethod.Required(), core.OutboundHTTPHeaders.Required(), core.OutboundHTTPBody.Required()}
		def.Response = pipeline.Spec{core.OutboundHTTPRaw.Required(), core.DialStartedAt.Optional()}
		def.Stages = []pipeline.Stage{core.SendHTTPStage}
		if name == "framed" {
			def.Response = pipeline.Spec{core.OutboundHTTPFramed.Required(), core.DialStartedAt.Optional()}
			def.Stages = []pipeline.Stage{core.ReadHTTPResponseStage, core.SendHTTPStage}
		}
		return pipeline.Compose(def)
	}
	operation, mode, _ := strings.Cut(name, ":")
	op := core.ProtocolOp(operation)
	def.Spaces = append(def.Spaces, op.Space())
	def.Request = core.UpstreamRequest
	filter := core.NewFilterInboundHeadersStage("", core.HeaderNames("X-Keep", "anthropic-beta"), core.HeadersMatching(regexp.MustCompile("^x-re-")))
	def.Stages = []pipeline.Stage{filter}
	var decode *pipeline.Step
	if op == core.OpenAIResponses {
		def.Request = core.UpstreamOpenAIResponsesRequest
		if mode == "ws" {
			def.Request = def.Request.With(core.OutboundHTTPHeaders.Optional(), core.OutboundWSConnectionKey.Required())
			def.Stages = []pipeline.Stage{websocketStage(options)}
			return pipeline.Compose(def)
		}
		var config core.DecodeOpenAIResponsesOptions
		if options.Field("customCompact") == true {
			config.Compact = func(body common.BufferedHTTPBody, req core.DecodeRequest, head core.ResponseHead) (jsonx.Value, error) {
				value, err := core.DecodeJSONObject(body, head)
				if err != nil {
					return nil, core.TransportErrorResult(err, &head).Err
				}
				result := value.ShallowCopy()
				result.Set("echoed_input", req.Payload.(*jsonx.Object).Field("input"))
				return result, nil
			}
		}
		decode = core.NewDecodeOpenAIResponsesStage(config)
	} else {
		decode = core.NewDecodeProtocolResponseStage(op, core.DecodeResponseOptions{})
		if op == core.AnthropicMessages || op == core.AnthropicMessagesCountTokens {
			def.Request = core.UpstreamAnthropicRequest
			def.Stages = append(def.Stages, core.AttachAnthropicBetaHeaderStage)
		}
	}
	def.Request = def.Request.With(core.InboundHTTPHeaders.Required())
	build := core.NewBuildHTTPRequestStage(op, core.BuildHTTPRequestOptions{Build: func(in core.BuildInput) (core.HTTPRequest, error) {
		base, _ := in.Upstream.Config.(*jsonx.Object).String("baseUrl")
		url := base + "/" + operation
		if in.Action == core.ActionCompact {
			url += "/compact"
		}
		body := in.Payload.(*jsonx.Object).ShallowCopy()
		body.Set("model", in.Model.Field("upstreamModelId"))
		return core.HTTPRequest{URL: url, Method: "POST", Headers: in.Headers, Body: common.HTTPRequestBody{Kind: common.BodyJSON, Value: body}}, nil
	}})
	def.Stages = append(def.Stages, build, decode, core.ReadHTTPResponseStageFor(op), core.SendHTTPStage)
	if mode == "session" {
		def.Name = "http"
		httpTail := pipeline.MustCompose(def)
		wsDef := def
		wsDef.Name = "ws"
		wsDef.Request = def.Request.With(core.OutboundWSConnectionKey.Required())
		wsDef.Stages = []pipeline.Stage{filter, websocketStage(options)}
		branch := core.NewResponsesSessionBranch(core.ResponsesSessionOptions{
			Name: "session",
			RetentionSeconds: func(core.SessionInput) (float64, error) {
				n, _ := jsonx.ReadFinite(options.Field("retentionSeconds"))
				return n, nil
			},
			WebSocketEnabled: func(core.SessionInput) (bool, error) { return options.Field("webSocketEnabled") != false, nil },
			ScopeKey: func(in core.SessionInput) (string, error) {
				if key, ok := in.Upstream.Config.(*jsonx.Object).String("scopeKey"); ok {
					return key, nil
				}
				return "scope", nil
			},
		})
		def.Name = name
		def.Stages = []pipeline.Stage{branch.MustBind(pipeline.Targets{{Key: core.SessionEdgeHTTP, Pipeline: httpTail}, {Key: core.SessionEdgeWS, Pipeline: pipeline.MustCompose(wsDef)}})}
	}
	return pipeline.Compose(def)
}

func websocketStage(options *jsonx.Object) *pipeline.Terminal {
	return core.NewSendResponsesWebSocketStage(core.SendResponsesWebSocketOptions{
		SupportsGracefulInterrupt: options.Field("supportsGracefulInterrupt") == true,
		Build: func(in core.BuildInput) (core.WebSocketMessage, error) {
			base, _ := in.Upstream.Config.(*jsonx.Object).String("baseUrl")
			url, err := core.ToWebSocketURL(base + "/openaiResponses")
			message := jsonx.NewObject(jsonx.M("type", "response.create"))
			message.Assign(in.Payload.(*jsonx.Object))
			message.Set("model", in.Model.Field("upstreamModelId"))
			return core.WebSocketMessage{URL: url, Headers: in.Headers, Message: message}, err
		},
		MaxMessageBytes: func(lines []httpx.HeaderLine) (int64, bool) {
			for _, line := range lines {
				if strings.EqualFold(line.Name, "x-max-bytes") {
					n, err := strconv.ParseInt(line.Value, 10, 64)
					return n, err == nil
				}
			}
			return 0, false
		},
		NewControlEventHandler: func(*shared.UpstreamSnapshot) core.ControlEventHandler {
			return func(event *jsonx.Object, _ core.DetachFunc) (bool, error) {
				return event.Field("type") == "vendor.control", nil
			}
		},
	})
}
