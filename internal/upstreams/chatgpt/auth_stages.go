package chatgpt

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type ActiveAccount struct{ Identity, Account *j.Object }

var AccountSpace = p.DefineSpace()
var accountKey = p.NewKey[ActiveAccount]("chatgpt.account")
var planKey = p.NewKey[string]("chatgpt.planType")
var responseSpec = p.Spec{c.Response.Required()}

func ReadActiveAccount(ctx context.Context, repo *c.RuntimeRepo, up *s.UpstreamSnapshot) (ActiveAccount, error) {
	config, err := ConfigFromSnapshot(up)
	if err != nil {
		return ActiveAccount{}, err
	}
	identity := shared.Account(config)
	row, err := repo.Upstreams.GetByID(ctx, up.ID)
	if err != nil {
		return ActiveAccount{}, err
	}
	if row == nil {
		return ActiveAccount{}, fmt.Errorf("ChatGPT upstream %s disappeared mid-request", up.ID)
	}
	state, err := shared.ReadState(row.State)
	if err != nil {
		return ActiveAccount{}, err
	}
	id := identity.Field("chatgptAccountId")
	if shared.FindAccountIndex(state, id) < 0 {
		return ActiveAccount{}, fmt.Errorf("ChatGPT upstream %s state has no credential for account %s", up.ID, common.StringOf(id))
	}
	return ActiveAccount{identity, shared.Account(state)}, nil
}

func Synthetic503(message string) c.OperationResult {
	return c.ProtocolErrorResult(503, j.NewObject(j.M("error", j.NewObject(j.M("type", "chatgpt_upstream_unavailable"), j.M("message", message)))), nil)
}

func short(result c.OperationResult) (p.Record, error) {
	return p.NewRecord(c.Response.Of(result)), nil
}

func unusableReason(account *j.Object) error {
	entry := object(account, "accessToken")
	if account.Field("refresh_token") != nil || AccessTokenUsable(entry, false) {
		return nil
	}
	return accessOnlyError(entry, false)
}

var loadAccount = p.StepDef{
	Name: "chatgpt:load-account", Request: p.Edge{Needs: p.Spec{c.Upstream.Required()}, Provides: p.Spec{accountKey.Required()}}, ShortCircuit: responseSpec,
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		if ctx.Err() != nil {
			return short(c.AbortedErrorResult(ctx, nil))
		}
		account, err := ReadActiveAccount(ctx, c.ServicesOf(scope).Repo, c.Upstream.Get(req))
		if err != nil {
			return p.Record{}, err
		}
		if state := text(account.Account, "state"); state != "active" {
			return short(Synthetic503("ChatGPT upstream is " + state))
		}
		if err := unusableReason(account.Account); err != nil {
			return short(Synthetic503(err.Error()))
		}
		return scope.Next(req.With(accountKey.Of(account))).Wait()
	},
}

var checkImagePlan = p.StepDef{
	Name: "chatgpt:check-image-plan", Request: p.Edge{Needs: p.Spec{planKey.Required()}, Consumes: p.Keys{planKey}}, ShortCircuit: responseSpec,
	Execute: func(_ context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		if !PlanSupportsImages(planKey.Get(req)) {
			return short(c.ProtocolErrorResult(403, j.NewObject(j.M("error", j.NewObject(j.M("type", "image_tools_unavailable"), j.M("message", "ChatGPT Free accounts do not provide Codex image tools.")))), nil))
		}
		return scope.Next(req.Without(planKey)).Wait()
	},
}

func extractError(v any) (code any, message string) {
	o, _ := v.(*j.Object)
	inner := object(o, "error")
	if str, ok := o.String("error"); ok {
		code = str
	} else {
		if inner == nil && o.Field("type") == "error" {
			inner = o
		}
		if s, ok := inner.String("code"); ok {
			code = s
		}
	}
	if s, ok := inner.String("message"); ok {
		return code, s
	}
	if s, ok := o.String("detail"); ok {
		return code, s
	}
	if code != nil {
		return code, code.(string)
	}
	message, _ = j.CutUTF16(common.JSONText(v), 256)
	return
}

func ParseUpstreamError(e *c.OperationError) (any, string) {
	switch e.Kind {
	case c.FailureProtocol:
		return extractError(e.Protocol)
	case c.FailureTransport:
		return nil, e.Cause.Error()
	case c.FailureRaw:
		var raw string
		switch e.Body.Kind {
		case common.BodyJSON:
			return extractError(e.Body.Value)
		case common.BodyText:
			raw = e.Body.Text
		case common.BodyBytes:
			raw = decodeText(e.Body.Bytes)
		}
		head, _ := j.CutUTF16(raw, 256)
		return nil, head
	}
	return nil, ""
}

func (a AccountRef) authError(ctx context.Context, err error) (p.Record, error) {
	if ctx.Err() != nil {
		return short(c.AbortedErrorResult(ctx, err))
	}
	var limit *c.OAuthTokenRateLimitError
	var terminal *OAuthSessionTerminatedError
	var only *AccessOnlyCredentialError
	switch {
	case errors.As(err, &limit):
		return short(c.RawErrorResult(c.ResponseHead{Status: limit.Status, Headers: limit.Headers}, limit.Body))
	case errors.As(err, &terminal):
		if saveErr := a.PersistTerminalState(ctx, "refresh_failed", terminal.UpstreamMessage, true); saveErr != nil {
			return p.Record{}, saveErr
		}
		return short(Synthetic503("ChatGPT refresh failed: " + terminal.UpstreamMessage))
	case errors.As(err, &only):
		return short(Synthetic503(only.Error()))
	case httpx.IsFailoverTransportError(err):
		return short(c.TransportErrorResult(err, nil))
	}
	return p.Record{}, err
}

var authenticate = p.StepDef{
	Name: "chatgpt:authenticate-request", Request: p.Edge{Needs: p.Spec{c.Upstream.Required(), c.OutboundHTTPHeaders.Optional(), accountKey.Required()}, Provides: p.Spec{c.OutboundHTTPHeaders.Required(), planKey.Required()}, Consumes: p.Keys{accountKey}},
	Response: p.Edge{Needs: responseSpec}, ShortCircuit: responseSpec, Execute: authenticateRequest,
}

func authenticateRequest(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
	if ctx.Err() != nil {
		return short(c.AbortedErrorResult(ctx, nil))
	}
	active := accountKey.Get(req)
	up := c.Upstream.Get(req)
	services := c.ServicesOf(scope)
	ref := AccountRef{services.Repo, up.ID, active.Identity.Field("chatgptAccountId")}
	opts := AccessOptions{InitialAccount: active.Account, Fetcher: services.Fetcher(up), Detach: c.DetachFrom(&scope.StageScope), StrictRotation: true}
	lease, err := ref.AcquireLease(ctx, opts)
	if err != nil {
		return ref.authError(ctx, err)
	}
	headers, _ := c.OutboundHTTPHeaders.Lookup(req)
	req = req.Without(accountKey)
	plan := text(active.Identity, "planType")
	entry, auth := lease.Entry, lease.AuthorizationHeader
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return short(c.AbortedErrorResult(ctx, nil))
		}
		if v, ok := entry.String("planType"); ok {
			plan = v
		}
		h := headers.With(p.Hidden("authorization", auth))
		if id, ok := ref.AccountID.(string); ok {
			h = h.With(p.Plain("chatgpt-account-id", id))
		}
		call := scope.Next(req.With(c.OutboundHTTPHeaders.Of(h), planKey.Of(plan)))
		res, err := call.Wait()
		if err != nil {
			return p.Record{}, err
		}
		result := c.Response.Get(res)
		if !c.IsUnauthorized(result) {
			return res, nil
		}
		code, message := ParseUpstreamError(c.OperationErrorOf(result))
		if active.Account.Field("refresh_token") == nil {
			_ = ref.PersistTerminalState(ctx, "session_terminated", message, true)
			return res, nil
		}
		if code == "token_invalidated" {
			if err := scope.Cancel(call); err != nil {
				return p.Record{}, err
			}
			if err := ref.PersistTerminalState(ctx, "session_terminated", message, true); err != nil {
				return p.Record{}, err
			}
			return short(Synthetic503("ChatGPT session terminated: " + message))
		}
		if attempt != 0 || lease.FreshlyMinted {
			return res, nil
		}
		if err := scope.Cancel(call); err != nil {
			return p.Record{}, err
		}
		if ctx.Err() != nil {
			return short(c.AbortedErrorResult(ctx, nil))
		}
		previousPlan := PlanObservation(entry)
		entry, err = lease.InvalidateAndCheckSibling(ctx)
		if err != nil {
			return ref.authError(ctx, err)
		}
		if ctx.Err() != nil {
			return short(c.AbortedErrorResult(ctx, nil))
		}
		if entry == nil {
			opts.InitialAccount = nil
			opts.Force = true
			opts.RetryPlan = previousPlan
			if opts.RetryPlan == nil && plan != "" {
				opts.RetryPlan = j.NewObject(j.M("planType", plan))
			}
			entry, err = ref.EnsureAccessToken(ctx, opts)
			if err != nil {
				return ref.authError(ctx, err)
			}
		}
		auth = p.NewSecret("Bearer " + text(entry, "token"))
	}
}

func (a AccountRef) detachQuota(ctx context.Context, detach c.DetachFunc, logger *p.Logger, snapshot *j.Object, message string, metricLimit *string) error {
	started := make(chan struct{})
	err := detach(func() {
		close(started)
		if err := a.PutQuota(context.WithoutCancel(ctx), snapshot, metricLimit); err != nil {
			logger.Warn(message, p.F("upstreamId", a.UpstreamID), p.F("accountId", a.AccountID), p.F("error", err.Error()))
		}
	})
	if err == nil {
		<-started
	}
	return err
}

func accountID(up *s.UpstreamSnapshot) (any, error) {
	config, err := ConfigFromSnapshot(up)
	if err != nil {
		return nil, err
	}
	return shared.Account(config).Field("chatgptAccountId"), nil
}

var captureQuota = p.StepDef{
	Name: "chatgpt:capture-quota", Request: p.Edge{Needs: p.Spec{c.Upstream.Required()}}, Response: p.Edge{Needs: responseSpec},
	Execute: func(ctx context.Context, req p.Record, scope *p.StepScope) (p.Record, error) {
		res, err := scope.Next(req).Wait()
		if err != nil {
			return p.Record{}, err
		}
		result := c.Response.Get(res)
		head := result.Value.Head
		if !result.OK() {
			e := c.OperationErrorOf(result)
			if (e.Kind != c.FailureRaw && e.Kind != c.FailureProtocol) || e.Head.Status != 429 {
				return res, nil
			}
			head = *e.Head
		}
		snapshot, err := ParseQuotaHeaders(head.Headers, time.Now(), !result.OK())
		if err != nil {
			return p.Record{}, err
		}
		if HasQuotaReading(snapshot) {
			up := c.Upstream.Get(req)
			id, err := accountID(up)
			if err != nil {
				return p.Record{}, err
			}
			ref := AccountRef{c.ServicesOf(scope).Repo, up.ID, id}
			// The x-codex-* windows belong to the default codex
			// series even when the active-limit header names another bucket.
			metricLimit := "codex"
			if err := ref.detachQuota(ctx, c.DetachFrom(&scope.StageScope), scope.Log(), snapshot, "ChatGPT quota snapshot persistence failed", &metricLimit); err != nil {
				return p.Record{}, err
			}
		}
		return res, nil
	},
}
