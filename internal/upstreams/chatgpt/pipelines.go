package chatgpt

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func (rc responsesContext) httpHeaders(in c.BuildInput) p.Headers {
	accept := "text/event-stream"
	if in.Action == c.ActionCompact {
		accept = "application/json"
	}
	headers := append(p.Headers{}, in.Headers...)
	return append(headers, BuildCodexWireHeaders(accept, rc.identity, &rc.turnMetadata.Header, rc.lite)...)
}

func (rc responsesContext) wsHeaders(in c.BuildInput) p.Headers {
	headers := append(p.Headers{}, in.Headers...)
	return append(headers, BuildCodexWebSocketWireHeaders(rc.identity, rc.turnMetadata.Header, rc.lite)...)
}

func responsesHTTP(in c.BuildInput) (c.HTTPRequest, error) {
	rc := contextKey.Get(in.Extra)
	body, model := in.Payload.(*j.Object), text(in.Model, "id")
	if in.Action == c.ActionCompact {
		return post(CompactPath, rc.httpHeaders(in), CompactBody(body, model)), nil
	}
	return post(ResponsesPath, rc.httpHeaders(in), ResponsesBody(body, model, rc.identity, rc.turnMetadata.Body, rc.clientMetadata)), nil
}

func responsesWS(in c.BuildInput) (c.WebSocketMessage, error) {
	rc := contextKey.Get(in.Extra)
	url, err := c.ToWebSocketURL(BackendBase + ResponsesPath)
	if err != nil {
		return c.WebSocketMessage{}, err
	}
	message := WebSocketBody(in.Payload.(*j.Object), text(in.Model, "id"), rc.identity, rc.turnMetadata.Body, rc.clientMetadata, rc.lite)
	return c.WebSocketMessage{URL: url, Headers: rc.wsHeaders(in), Message: message, Control: rc.control(in.Upstream.ID)}, nil
}

var transportSpaces = []*p.Space{c.UpstreamSpace, c.OpenAIResponses.Space(), ResponsesContextSpace}
var transportRequest = c.UpstreamOpenAIResponsesRequest.With(c.OutboundHTTPHeaders.Required(), contextKey.Required())
var wsRequest = transportRequest.With(c.OutboundWSConnectionKey.Required())

func sessionBranch(name string) *p.BoundBranch {
	needs := p.Spec{contextKey.Required()}
	session := c.NewResponsesSessionBranch(c.ResponsesSessionOptions{
		Name: name + ":manage-session", Needs: needs,
		RetentionSeconds: func(c.SessionInput) (float64, error) { return 0, nil },
		WebSocketEnabled: func(c.SessionInput) (bool, error) { return true, nil },
		ScopeKey: func(in c.SessionInput) (string, error) {
			id, err := accountID(in.Upstream)
			if err != nil {
				return "", err
			}
			return common.JSONText(j.NewArray(id, contextKey.Get(in.Extra).lite)), nil
		},
	})
	restore := p.MustStep(restoreOutput)
	http := p.MustCompose(p.PipelineDef{Name: name + ":http", Spaces: transportSpaces, Request: transportRequest, Response: c.OperationResponseSpec, Stages: []p.Stage{
		restore, c.NewBuildHTTPRequestStage(c.OpenAIResponses, c.BuildHTTPRequestOptions{Name: name + ":build-http-request", Build: responsesHTTP, Needs: needs, Consumes: p.Keys{contextKey}}),
		c.NewDecodeOpenAIResponsesStage(c.DecodeOpenAIResponsesOptions{}), c.ReadHTTPResponseStageFor(c.OpenAIResponses), p.MustStep(ensureSSE), c.SendHTTPStage,
	}})
	ws := p.MustCompose(p.PipelineDef{Name: name + ":ws", Spaces: transportSpaces, Request: wsRequest, Response: c.OperationResponseSpec, Stages: []p.Stage{
		restore, c.NewSendResponsesWebSocketStage(c.SendResponsesWebSocketOptions{Name: name + ":send-ws", Needs: needs, Build: responsesWS, MaxMessageBytes: maxMessageBytes, SupportsGracefulInterrupt: true}),
	}})
	return session.MustBind(p.Targets{{Key: c.SessionEdgeWS, Pipeline: ws}, {Key: c.SessionEdgeHTTP, Pipeline: http}})
}

var searchHeaders = c.HeaderNames(turnHeader)
var imageHeaders = c.HeaderNames("x-codex-image-turn-id", "originator")

func imageWireHeaders(in p.Headers, origin, turnID string) p.Headers {
	if origin == "" {
		origin = Originator
	}
	return p.Headers{
		p.Plain("originator", origin),
		p.Plain("user-agent", UserAgent),
		p.Plain("version", CLIVersion),
		p.Plain("accept", "application/json"),
		p.Plain("content-type", "application/json"),
		p.Plain("x-codex-image-turn-id", turnID),
	}
}

func imageRequest(op c.ProtocolOp, in c.BuildInput) (c.HTTPRequest, error) {
	origin, _, err := trimHeaderString(in.Headers, "originator")
	if err != nil {
		return c.HTTPRequest{}, err
	}
	turnID, found, err := trimHeaderString(in.Headers, "x-codex-image-turn-id")
	if err != nil {
		return c.HTTPRequest{}, err
	}
	if !found {
		turnID = UUIDV7()
	}
	headers := imageWireHeaders(in.Headers, origin, turnID)
	id := text(in.Model, "id")
	if op == c.OpenAIImagesEdits {
		return post(EditsPath, headers, openaiimages.EditsJSON(in.Payload.(*openaiimages.EditsRequest), id)), nil
	}
	body := in.Payload.(*j.Object).ShallowCopy()
	body.Set("model", id)
	return post(GenerationsPath, headers, body), nil
}

func searchRequest(in c.BuildInput) (c.HTTPRequest, error) {
	body := in.Payload.(*j.Object)
	var requestID string
	if id := StringField(body, "id"); id != nil {
		requestID = id.(string)
	} else {
		requestID = UUIDV7()
	}
	account := accountKey.Get(in.Extra)
	identity := RequestIdentity{
		InstallationID:  text(account.Account, "openaiDeviceId"),
		SessionID:       requestID,
		ThreadID:        requestID,
		ClientRequestID: requestID,
		TurnID:          UUIDV7(),
		WindowID:        requestID + ":0",
	}
	var turnMetadataJSON *string
	turn, err := TrimHeader(in.Headers, turnHeader)
	if err != nil {
		return c.HTTPRequest{}, err
	}
	if turn != nil {
		s := turn.(string)
		turnMetadataJSON = &s
	}
	headers := BuildCodexWireHeaders("application/json", identity, turnMetadataJSON, false)
	out := body.ShallowCopy()
	out.Set("id", requestID)
	out.Set("model", text(in.Model, "id"))
	return post(AlphaSearchPath, headers, out), nil
}

var Pipelines = newPipelines()

func newPipelines() map[c.ProtocolOp]*p.Pipeline {
	pipes := map[c.ProtocolOp]*p.Pipeline{}
	load, auth, capture := p.MustStep(loadAccount), p.MustStep(authenticate), p.MustStep(captureQuota)
	for _, op := range []c.ProtocolOp{c.OpenAIResponses, c.AlphaSearch, c.OpenAIImagesGenerations, c.OpenAIImagesEdits} {
		name := Kind + ":" + op.Slug()
		def := p.PipelineDef{Name: name, Spaces: []*p.Space{c.UpstreamSpace, op.Space(), AccountSpace}, Request: c.UpstreamRequest.With(c.InboundHTTPHeaders.Required()), Response: c.OperationResponseSpec}
		if op == c.OpenAIResponses {
			def.Spaces = append(def.Spaces, ResponsesContextSpace)
			def.Request = c.UpstreamOpenAIResponsesRequest.With(c.InboundHTTPHeaders.Required())
			def.Stages = []p.Stage{load, p.MustStep(deriveContext), p.MustStep(shapePayload), p.MustStep(liteMembrane), auth, capture, sessionBranch(name)}
		} else {
			allow := imageHeaders
			build := func(in c.BuildInput) (c.HTTPRequest, error) { return imageRequest(op, in) }
			needs := p.Spec{}
			if op == c.AlphaSearch {
				allow = searchHeaders
				build = searchRequest
				needs = p.Spec{accountKey.Required()}
			}
			def.Stages = []p.Stage{c.NewFilterInboundHeadersStage(name+":filter-inbound-headers", allow), load, c.NewBuildHTTPRequestStage(op, c.BuildHTTPRequestOptions{Name: name + ":build-http-request", Build: build, Needs: needs}), auth}
			if op != c.AlphaSearch {
				def.Stages = append(def.Stages, p.MustStep(checkImagePlan))
			}
			def.Stages = append(def.Stages, capture, c.NewDecodeProtocolResponseStage(op, c.DecodeResponseOptions{}), c.ReadHTTPResponseStageFor(op), c.SendHTTPStage)
		}
		pipes[op] = p.MustCompose(def)
	}
	return pipes
}

var Registration = &c.Registration{
	Kind:             Kind,
	DefaultOptions:   DefaultOptions,
	CatalogMode:      s.RemoteCatalog,
	Pipelines:        Pipelines,
	GetModels:        GetModels,
	RunScheduledTask: RunScheduledTask,
}
