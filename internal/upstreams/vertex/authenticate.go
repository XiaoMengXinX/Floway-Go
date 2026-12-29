package vertex

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func attachAuthHeaders(headers pipeline.Headers, parsed ParsedConfig, token string) pipeline.Headers {
	for _, h := range CredentialsRequestHeaders(parsed.Credentials, parsed.Config.Field("projectId").(string)) {
		headers = headers.With(h)
	}
	return headers.With(pipeline.Hidden("authorization", pipeline.NewSecret("Bearer "+token)))
}

func acquireLease(ctx context.Context, upstream *shared.UpstreamSnapshot, parsed ParsedConfig, scope *pipeline.StepScope, force bool) (Lease, *core.OperationResult, error) {
	services := core.ServicesOf(scope)
	logger := scope.Log()
	lease, err := AcquireAccessToken(ctx, TokenRequest{
		UpstreamID: upstream.ID, Version: upstream.Version, Credentials: parsed.Credentials,
		Fetcher: services.Fetcher(upstream), Repo: services.Repo.Upstreams,
		ForceRefresh: force, Detach: core.DetachFrom(&scope.StageScope),
		OnPersistError: func(err error) {
			logger.Warn("Failed to persist Vertex access token", pipeline.F("upstreamId", upstream.ID), pipeline.F("error", err))
		},
	})
	if err == nil {
		return lease, nil, nil
	}
	var exchange *TokenExchangeError
	var failure core.OperationResult
	switch {
	case ctx.Err() != nil:
		failure = core.AbortedErrorResult(ctx, err)
	case errors.As(err, &exchange):
		headers := make(http.Header)
		for _, line := range exchange.Headers.Lines() {
			headers.Add(line.Name, line.Value)
		}
		failure = core.RawErrorResult(core.ResponseHead{Status: exchange.Status, Headers: pipeline.HeadersFromHTTP(headers)}, exchange.Body)
	case httpx.IsFailoverTransportError(err):
		failure = core.TransportErrorResult(err, nil)
	default:
		return Lease{}, nil, err
	}
	return Lease{}, &failure, nil
}

var authenticateRequestDef = pipeline.StepDef{
	Name: "vertex:authenticate-request",
	Request: pipeline.Edge{
		Needs:    pipeline.Spec{core.Upstream.Required(), core.OutboundHTTPHeaders.Required()},
		Provides: pipeline.Spec{core.OutboundHTTPHeaders.Required()},
	},
	Response:     pipeline.Edge{Needs: pipeline.Spec{core.Response.Required()}},
	ShortCircuit: pipeline.Spec{core.Response.Required()},
	Execute:      authenticateRequest,
}
var AuthenticateRequestStage = pipeline.MustStep(authenticateRequestDef)

func authenticateRequest(ctx context.Context, req pipeline.Record, scope *pipeline.StepScope) (pipeline.Record, error) {
	aborted := func() pipeline.Record { return pipeline.NewRecord(core.Response.Of(core.AbortedErrorResult(ctx, nil))) }
	if ctx.Err() != nil {
		return aborted(), nil
	}
	upstream := core.Upstream.Get(req)
	parsed, err := ParseUpstreamSnapshot(upstream)
	if err != nil {
		return pipeline.Record{}, err
	}
	headers := core.OutboundHTTPHeaders.Get(req)
	for retry := false; ; retry = true {
		lease, failure, err := acquireLease(ctx, upstream, parsed, scope, retry)
		if err != nil {
			return pipeline.Record{}, err
		}
		if failure != nil {
			return pipeline.NewRecord(core.Response.Of(*failure)), nil
		}
		call := scope.Next(req.With(core.OutboundHTTPHeaders.Of(attachAuthHeaders(headers, parsed, lease.Token))))
		response, err := call.Wait()
		if err != nil || !core.IsUnauthorized(core.Response.Get(response)) {
			return response, err
		}
		if retry || lease.FreshlyMinted {
			return response, lease.Invalidate(context.WithoutCancel(ctx))
		}
		if err := scope.Cancel(call); err != nil {
			return pipeline.Record{}, err
		}
		if ctx.Err() != nil {
			return aborted(), nil
		}
		if err := lease.Invalidate(context.WithoutCancel(ctx)); err != nil {
			return pipeline.Record{}, err
		}
		if ctx.Err() != nil {
			return aborted(), nil
		}
	}
}
