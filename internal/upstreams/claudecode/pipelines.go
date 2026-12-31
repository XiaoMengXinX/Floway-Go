package claudecode

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const MessagesEndpoint = "https://api.anthropic.com/v1/messages?beta=true"
const messagesName = Kind + ":anthropic-messages"

var AccountSpace = p.DefineSpace()
var accountKey = p.NewKey[*j.Object]("claudeCode.account")
var Pipelines = map[c.ProtocolOp]*p.Pipeline{
	c.AnthropicMessages: p.MustCompose(p.PipelineDef{
		Name: messagesName, Spaces: []*p.Space{c.UpstreamSpace, c.AnthropicMessages.Space(), AccountSpace},
		Request: c.UpstreamAnthropicRequest.With(c.InboundHTTPHeaders.Required()), Response: c.OperationResponseSpec,
		Stages: []p.Stage{
			c.NewFilterInboundHeadersStage(Kind+":filter-inbound-headers", c.ClaudeCodeInboundHeaders...), c.AttachAnthropicBetaHeaderStage,
			p.MustStep(loadAccountDef), p.MustStep(buildRequestDef), p.MustStep(authenticateDef), p.MustStep(observeSentinelDef),
			p.MustStep(captureQuotaDef),
			c.NewDecodeProtocolResponseStage(c.AnthropicMessages, c.DecodeResponseOptions{Name: messagesName + ":decode-protocol-response", Stream: c.NewStreamDecoder(DecodeMessagesStream)}),
			c.ReadHTTPResponseStageFor(c.AnthropicMessages), c.SendHTTPStage,
		},
	}),
}
var Registration = &c.Registration{Kind: Kind, DefaultOptions: DefaultOptions, CatalogMode: s.RemoteCatalog, Pipelines: Pipelines, GetModels: GetModels, RunScheduledTask: RunScheduledTask}

func errorBody(kind, message string) *j.Object {
	return j.NewObject(j.M("type", "error"), j.M("error", j.NewObject(j.M("type", kind), j.M("message", message))))
}

func Synthetic503(message string) c.OperationResult {
	return c.ProtocolErrorResult(503, errorBody("claude_code_upstream_unavailable", message), nil)
}

func Synthetic429(message, retryAt string, now float64) c.OperationResult {
	delay := math.Max(0, math.Ceil((dateMS(retryAt)-now)/1000))
	return c.ProtocolErrorResult(429, errorBody("rate_limit_error", message), p.Headers{p.Plain("retry-after", j.FormatFloat(delay))})
}

func short(result c.OperationResult) (p.Record, error) {
	return p.NewRecord(c.Response.Of(result)), nil
}

var loadAccountDef = p.StepDef{
	Name: Kind + ":load-account", Request: p.Edge{Needs: p.Spec{c.Upstream.Required(), c.RequestModel.Required()}, Provides: p.Spec{accountKey.Required()}},
	ShortCircuit: p.Spec{c.Response.Required()},
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		if ctx.Err() != nil {
			return short(c.AbortedErrorResult(ctx, nil))
		}
		id := c.Upstream.Get(req).ID
		a, err := loadAccount(ctx, c.ServicesOf(scope).Repo, id)
		if err != nil {
			return p.Record{}, err
		}
		if a == nil {
			return p.Record{}, fmt.Errorf("Claude Code upstream %s disappeared mid-request", id)
		}
		if a.Field("state") != "active" {
			return short(Synthetic503("Claude Code account is " + text(a, "state") + ": " + text(a, "stateMessage")))
		}
		now := float64(time.Now().UnixMilli())
		if until := shared.RateLimitedUntil(object(a, "quotaSnapshot"), now, text(c.RequestModel.Get(req), "upstreamModelId")); until != nil {
			return short(Synthetic429("Claude Code upstream rate-limited until "+*until, *until, now))
		}
		return scope.Next(req.With(accountKey.Of(a))).Wait()
	},
}

func addOAuthBeta(headers p.Headers) (p.Headers, error) {
	value, ok, err := headers.Get("anthropic-beta")
	if err != nil {
		return nil, err
	}
	if !ok {
		return headers.With(p.Plain("anthropic-beta", oauthBeta)), nil
	}
	if slices.Contains(strings.Split(value, ","), oauthBeta) {
		return headers, nil
	}
	return headers.With(p.Plain("anthropic-beta", oauthBeta+","+value)), nil
}

func ShapeRequest(ctx context.Context, input c.ClaudeCodeProfileInput) (c.ClaudeCodeRequest, error) {
	result, err := c.ShapeClaudeCodeRequest(ctx, input)
	if err == nil && !result.Shaped {
		result.Headers, err = addOAuthBeta(result.Headers)
	}
	return result, err
}

var buildRequestDef = p.StepDef{
	Name: messagesName + ":build-http-request", Request: p.Edge{
		Needs:    c.UpstreamRequest.With(c.AnthropicBeta.Optional(), c.OutboundHTTPHeaders.Optional()),
		Provides: p.Spec{c.OutboundHTTPURL.Required(), c.OutboundHTTPMethod.Required(), c.OutboundHTTPHeaders.Required(), c.OutboundHTTPBody.Required()}},
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		model := c.RequestModel.Get(req)
		id := text(model, "upstreamModelId")
		headers, _ := c.OutboundHTTPHeaders.Lookup(req)
		beta, _ := c.AnthropicBeta.Lookup(req)
		services := c.ServicesOf(scope)
		shaped, err := ShapeRequest(ctx, c.ClaudeCodeProfileInput{
			UpstreamID: c.Upstream.Get(req).ID, Model: model, Payload: c.ObjectPayload.Get(req),
			Headers: headers, AnthropicBeta: beta, FileStore: services.FileStore,
		})
		if err != nil {
			return p.Record{}, err
		}
		headers = shaped.Headers
		if shaped.Shaped && !headers.Has("content-type") {
			headers = headers.With(p.Plain("content-type", "application/json"))
		}
		body := shaped.Payload.ShallowCopy()
		body.Set("model", id)
		body.Set("stream", true)
		return scope.Next(req.With(c.OutboundHTTPURL.Of(MessagesEndpoint), c.OutboundHTTPMethod.Of("POST"), c.OutboundHTTPHeaders.Of(headers),
			c.OutboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyJSON, Value: body}))).Wait()
	},
}

func authError(ctx context.Context, err error) (p.Record, error) {
	var limit *c.OAuthTokenRateLimitError
	var ended *OAuthSessionTerminatedError
	switch {
	case ctx.Err() != nil:
		return short(c.AbortedErrorResult(ctx, err))
	case errors.As(err, &limit):
		return short(c.RawErrorResult(c.ResponseHead{Status: limit.Status, Headers: limit.Headers}, limit.Body))
	case errors.As(err, &ended):
		return short(Synthetic503("Claude Code refresh failed: " + ended.UpstreamMessage))
	case httpx.IsFailoverTransportError(err):
		return short(c.TransportErrorResult(err, nil))
	default:
		return p.Record{}, err
	}
}

var authenticateDef = p.StepDef{
	Name: Kind + ":authenticate-request", Request: p.Edge{Needs: p.Spec{c.Upstream.Required(), c.OutboundHTTPHeaders.Required(), accountKey.Required()},
		Provides: p.Spec{c.OutboundHTTPHeaders.Required()}, Consumes: p.Keys{accountKey}},
	Response: p.Edge{Needs: p.Spec{c.Response.Required()}}, ShortCircuit: p.Spec{c.Response.Required()},
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		if ctx.Err() != nil {
			return short(c.AbortedErrorResult(ctx, nil))
		}
		services := c.ServicesOf(scope)
		upstream := c.Upstream.Get(req)
		args := TokenRequest{UpstreamID: upstream.ID, Repo: services.Repo, Fetcher: services.Fetcher(upstream), Detach: c.DetachFrom(&scope.StageScope), InitialAccount: accountKey.Get(req)}
		headers := c.OutboundHTTPHeaders.Get(req)
		req = req.Without(accountKey)
		for retry := false; ; retry = true {
			lease, err := AcquireAccessTokenLease(ctx, args)
			if err != nil {
				return authError(ctx, err)
			}
			if retry && ctx.Err() != nil {
				return short(c.AbortedErrorResult(ctx, nil))
			}
			call := scope.Next(req.With(c.OutboundHTTPHeaders.Of(headers.With(p.Hidden("authorization", lease.AuthorizationHeader)))))
			res, err := call.Wait()
			if err != nil || retry || lease.TokenKind == "setup-token" || lease.FreshlyMinted || !c.IsUnauthorized(c.Response.Get(res)) {
				return res, err
			}
			if err := scope.Cancel(call); err != nil {
				return p.Record{}, err
			}
			if ctx.Err() != nil {
				return short(c.AbortedErrorResult(ctx, nil))
			}
			if err := lease.Invalidate(ctx); err != nil {
				return p.Record{}, err
			}
			if ctx.Err() != nil {
				return short(c.AbortedErrorResult(ctx, nil))
			}
			args.InitialAccount = nil
		}
	},
}
