package controlplane

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane/usageapi"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var callbackSchema = z.Object(z.F("code", z.String().Min(1)), z.F("verifier", z.String().Min(1)), z.F("state", z.String().Min(1)))
var exchangeBody = cp.RecordOnlyBody.Extend(z.F("credentials_json", z.String().Min(1).ExactOptional()), z.F("callback", callbackSchema.ExactOptional())).Refine(func(v any) bool {
	o := v.(*j.Object)
	return o.Has("credentials_json") != o.Has("callback")
}, "Provide exactly one of credentials_json or callback")
var setupExchangeBody = cp.RecordOnlyBody.Extend(z.F("callback", callbackSchema))

const wrongKind = "Upstream is not a Claude Code upstream"

type RouteServices struct {
	Resolve   usageapi.Resolver
	GetStored func(context.Context, string) (*repo.StoredUpstream, error)
	Scheduler func(*http.Request) platform.BackgroundScheduler
}

func NewRoutes(deps cp.RouteDeps) http.Handler {
	return RouteServices{
		Resolve: usageapi.Resolve,
		GetStored: func(ctx context.Context, id string) (*repo.StoredUpstream, error) {
			db, err := repo.Get()
			if err != nil {
				return nil, err
			}
			return db.Upstreams.GetByID(ctx, id)
		},
		Scheduler: deps.Background,
	}.Handler(deps)
}

func (svc RouteServices) Handler(deps cp.RouteDeps) http.Handler {
	mux := http.NewServeMux()
	register := func(path, kind, action string, schema z.Schema) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			value, err := gw.Validate(r, "json", schema)
			if err != nil {
				_ = gw.WriteError(w, r, 400, err.Error())
				return
			}
			user, err := gw.UserFromContext(r.Context())
			if err != nil {
				_ = gw.InternalErrorResponse(w, r, err)
				return
			}
			body := value.(*j.Object)
			record, _ := body.Object("record")
			id, _ := record.String("id")
			subject := j.NewObject(j.M("id", j.Int(user.ID)), j.M("username", user.Username), j.M("isAdmin", user.IsAdmin))
			if status, msg := deps.FullUpstreamActionError(subject, id); status != 0 {
				_ = gw.WriteError(w, r, status, msg)
				return
			}
			a := adminAction{svc: svc, deps: deps, req: r, id: id, kind: kind, actor: user.ID, record: record, body: body}
			status, result, err := a.execute(context.WithoutCancel(r.Context()), action)
			if err != nil {
				_ = gw.InternalErrorResponse(w, r, err)
				return
			}
			_ = gw.WriteJSON(w, r, status, result)
		})
	}
	register("/oauth/authorize-url", "oauth", "authorize", cp.OAuthAuthorizeURLBody)
	register("/setup-token/authorize-url", "setup-token", "authorize", cp.OAuthAuthorizeURLBody)
	register("/oauth/exchange", "oauth", "exchange", exchangeBody)
	register("/setup-token/exchange", "setup-token", "exchange", setupExchangeBody)
	register("/oauth/refresh", "oauth", "refresh", cp.RecordOnlyBody)
	register("/probe", "", "probe", cp.RecordOnlyBody)
	return mux
}

type adminAction struct {
	svc          RouteServices
	deps         cp.RouteDeps
	req          *http.Request
	id, kind     string
	actor        int64
	record, body *j.Object
	token        cc.TokenRequest
	location     string
}

func field(o *j.Object, key string) string { v, _ := o.String(key); return v }
func failure(status int, message string) (int, *j.Object, error) {
	return status, j.NewObject(j.M("error", message)), nil
}

func upstreamFailure(status int, err error) (int, *j.Object, error) {
	msg, _ := cp.UpstreamErrorMessage(err)
	return failure(status, msg)
}

func (a *adminAction) options() cp.FetcherOptions {
	opts := cp.FetcherOptions{RuntimeLocation: &a.location}
	if a.id != "" {
		opts.UpstreamID = &a.id
	}
	if list, ok := a.record.Array("proxy_fallback_list"); ok {
		opts.Override = make([]s.ProxyFallbackEntry, list.Len())
		for i, raw := range list.All() {
			item := raw.(*j.Object)
			opts.Override[i].ID = field(item, "id")
			colos, _ := item.Array("colos")
			for _, colo := range colos.All() {
				opts.Override[i].Colos = append(opts.Override[i].Colos, colo.(string))
			}
		}
	}
	return opts
}

func (a *adminAction) execute(ctx context.Context, action string) (int, *j.Object, error) {
	if action == "authorize" {
		url := cc.BuildAuthorizeURL(field(a.body, "state"), field(a.body, "challenge"), a.kind)
		return 200, j.NewObject(j.M("authorize_url", url)), nil
	}
	if a.record.Field("kind") != cc.Kind {
		if action == "probe" {
			return failure(400, "Quota probe is only supported for claude-code upstreams")
		}
		return failure(400, wrongKind)
	}
	if action == "refresh" {
		if a.id == "" {
			return failure(400, "refresh requires a persisted upstream")
		}
		state, err := shared.ReadUpstreamState(a.record.Field("state"))
		if err != nil {
			return 0, nil, err
		}
		account := shared.Account(state)
		if account.Field("state") != "active" {
			return failure(400, "Claude Code upstream is "+field(account, "state")+"; re-run OAuth exchange to recover")
		}
		if account.Field("tokenKind") == "setup-token" {
			return failure(400, "Setup-token credentials cannot be refreshed; re-run setup-token exchange to rotate")
		}
	}
	a.location = gw.GetRuntimeLocation()
	fetch, store, err := a.svc.Resolve(ctx, a.options())
	if err != nil {
		return upstreamFailure(400, err)
	}
	a.token = cc.TokenRequest{UpstreamID: a.id, Repo: store, Fetcher: fetch, Force: action == "refresh"}
	switch action {
	case "exchange":
		return a.exchange(ctx)
	case "refresh":
		return a.refresh(ctx)
	default:
		return a.probe(ctx)
	}
}

func (a *adminAction) exchange(ctx context.Context) (int, *j.Object, error) {
	var patch *j.Object
	var err error
	if credentials, ok := a.body.String("credentials_json"); ok {
		patch, err = cc.ImportFromCredentialsJSON(ctx, credentials, a.token.Fetcher)
	} else {
		cb, _ := a.body.Object("callback")
		patch, err = cc.ImportFromCallback(ctx, a.token.Fetcher, field(cb, "code"), field(cb, "verifier"), field(cb, "state"), a.kind)
	}
	if err != nil {
		return upstreamFailure(400, err)
	}
	if a.id != "" {
		previous, err := a.svc.GetStored(ctx, a.id)
		if err != nil {
			return 0, nil, err
		}
		if previous == nil {
			return failure(404, "Upstream not found")
		}
		if previous.Kind != cc.Kind {
			return failure(400, wrongKind)
		}
		next := previous.UpstreamRecord
		next.Config = patch.Field("config")
		next.State = patch.Field("state")
		next.UpdatedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		_, err = a.deps.SaveUpstream(ctx, cp.Change{Previous: &previous.UpstreamRecord, PreviousVersion: previous.Version, PreviousModelsCache: previous.ModelsCache,
			Next: &next, RuntimeLocation: &a.location, Scheduler: a.svc.Scheduler(a.req)})
		if err != nil {
			return 0, nil, err
		}
	}
	return 200, j.NewObject(j.M("patch", patch)), nil
}

func (a *adminAction) refresh(ctx context.Context) (int, *j.Object, error) {
	if _, err := cc.EnsureAccessToken(ctx, a.token); err != nil {
		var ended *cc.OAuthSessionTerminatedError
		if errors.As(err, &ended) {
			return failure(400, "Claude Code refresh failed: "+ended.UpstreamMessage+". Re-run OAuth exchange to recover.")
		}
		return upstreamFailure(502, err)
	}
	current, err := a.token.Repo.Upstreams.GetByID(ctx, a.id)
	if err != nil {
		return 0, nil, err
	}
	if current == nil {
		return failure(404, "Upstream not found")
	}
	return 200, j.NewObject(j.M("patch", j.NewObject(j.M("state", current.State)))), nil
}

func (a *adminAction) logProbe(err error) {
	fields := j.NewObject(j.M("upstream_id", a.id), j.M("action", "quota_probe"), j.M("actor", j.Int(a.actor)))
	if err != nil {
		fields.Set("outcome", "error")
		fields.Set("error", err.Error())
	} else {
		fields.Set("outcome", "ok")
	}
	cc.LogInfo("claude_code_admin_action", fields)
}

func (a *adminAction) probe(ctx context.Context) (int, *j.Object, error) {
	var entry *j.Object
	var posted *j.Object
	var err error
	if a.id != "" {
		access, e := cc.EnsureAccessToken(ctx, a.token)
		entry, err = access.Entry, e
	} else {
		posted, err = shared.ReadUpstreamState(a.record.Field("state"))
		if err == nil {
			entry, _ = shared.Account(posted).Object("accessToken")
			if entry == nil {
				return failure(400, "Draft account has no fresh access token; run OAuth refresh first")
			}
		}
	}
	if err != nil {
		a.logProbe(err)
		var ended *cc.OAuthSessionTerminatedError
		if errors.As(err, &ended) {
			return failure(503, "Claude Code refresh failed: "+ended.UpstreamMessage)
		}
		return upstreamFailure(502, err)
	}
	probe, err := cc.FetchUsageProbe(ctx, field(entry, "token"), a.token.Fetcher)
	if err != nil {
		a.logProbe(err)
		return upstreamFailure(502, err)
	}
	if posted == nil {
		posted, err = shared.ReadUpstreamState(a.record.Field("state"))
		if err != nil {
			return 0, nil, err
		}
	}
	patch := cc.MergeUsageProbe(posted, probe)
	if a.id != "" {
		if err := cc.PersistUsageProbe(ctx, a.id, probe, a.token.Repo); err != nil {
			return 0, nil, err
		}
	}
	a.logProbe(nil)
	result := probe.ShallowCopy()
	result.Set("patch", j.NewObject(j.M("state", patch)))
	return 200, result, nil
}
