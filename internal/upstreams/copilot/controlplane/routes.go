package controlplane

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gw "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/copilot"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane/usageapi"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	startPath = "/oauth/device-login/start"
	pollPath  = "/oauth/device-login/poll"
	quotaPath = "/quota"
	wrongKind = "Upstream is not a Copilot upstream"
)

var pollBody = cp.RecordOnlyBody.Extend(z.F("deviceCode", z.String().Min(1)))

type RouteServices struct {
	Resolve   usageapi.Resolver
	GetStored func(context.Context, string) (*repo.StoredUpstream, error)
	Scheduler func(*http.Request) platform.BackgroundScheduler
}

func NewRoutes(deps cp.RouteDeps) http.Handler {
	return RouteServices{Resolve: usageapi.Resolve, GetStored: func(ctx context.Context, id string) (*repo.StoredUpstream, error) {
		db, err := repo.Get()
		if err != nil {
			return nil, err
		}
		return db.Upstreams.GetByID(ctx, id)
	}, Scheduler: deps.Background}.Handler(deps)
}

func (svc RouteServices) Handler(deps cp.RouteDeps) http.Handler {
	mux := http.NewServeMux()
	for path, schema := range map[string]z.Schema{startPath: cp.RecordOnlyBody, pollPath: pollBody, quotaPath: cp.RecordOnlyBody} {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			raw, err := gw.Validate(r, "json", schema)
			if err != nil {
				_ = gw.WriteError(w, r, 400, err.Error())
				return
			}
			body := raw.(*j.Object)
			record, _ := body.Object("record")
			a := action{req: r, svc: svc, deps: deps, path: path, id: field(record, "id"), location: gw.GetRuntimeLocation()}
			status, out, err := a.run(context.WithoutCancel(r.Context()), record, field(body, "deviceCode"))
			if err != nil {
				_ = gw.InternalErrorResponse(w, r, err)
				return
			}
			_ = gw.WriteJSON(w, r, status, out)
		})
	}
	return mux
}

type action struct {
	req                      *http.Request
	svc                      RouteServices
	deps                     cp.RouteDeps
	path, id, location, host string
	fetch                    httpx.Fetcher
	repo                     *core.RuntimeRepo
}

func field(o *j.Object, k string) string { s, _ := o.String(k); return s }
func (a *action) fail(status int, reason any) (int, any, error) {
	msg, err := cp.UpstreamErrorMessage(reason)
	if err != nil {
		return 0, nil, err
	}
	out := j.NewObject()
	if a.path == pollPath {
		out.Set("status", "error")
	}
	out.Set("error", msg)
	return status, out, nil
}

func parseDraftConfig(raw any) (string, error) {
	o, _ := raw.(*j.Object)
	host, ok := o.String("githubHost")
	if !ok {
		return "", errors.New("Copilot config must include a GitHub host")
	}
	return c.NormalizeGitHubHost(host)
}

func (a *action) run(ctx context.Context, record *j.Object, code string) (int, any, error) {
	user, err := gw.UserFromContext(ctx)
	if err != nil {
		return 0, nil, err
	}
	subject := j.NewObject(j.M("id", j.Int(user.ID)), j.M("username", user.Username), j.M("isAdmin", user.IsAdmin))
	if status, msg := a.deps.FullUpstreamActionError(subject, a.id); status != 0 {
		return a.fail(status, msg)
	}
	if record.Field("kind") != "copilot" {
		return a.fail(400, wrongKind)
	}
	a.host, err = parseDraftConfig(record.Field("config"))
	if err != nil {
		return a.fail(400, err)
	}
	config, _ := record.Object("config")
	token := field(config, "githubToken")
	if a.path == quotaPath && token == "" {
		return a.fail(400, "Copilot upstream has no GitHub token")
	}
	opts := cp.FetcherOptions{RuntimeLocation: &a.location}
	if list, ok := record.Array("proxy_fallback_list"); ok {
		opts.Override = make([]s.ProxyFallbackEntry, list.Len())
		for i, v := range list.All() {
			o := v.(*j.Object)
			opts.Override[i].ID = field(o, "id")
			colos, _ := o.Array("colos")
			for _, x := range colos.All() {
				opts.Override[i].Colos = append(opts.Override[i].Colos, x.(string))
			}
		}
	}
	a.fetch, a.repo, err = a.svc.Resolve(ctx, opts)
	if err != nil {
		return a.fail(400, err)
	}
	switch a.path {
	case startPath:
		result, err := c.StartGitHubDeviceFlow(ctx, a.host, a.fetch)
		if err != nil {
			return a.fail(502, err)
		}
		if result.Field("ok") == false {
			return a.fail(502, result.Field("error"))
		}
		return 200, result.Field("data"), nil
	case pollPath:
		return a.poll(ctx, code)
	default:
		return a.quota(ctx, token)
	}
}

func (a *action) seat(ctx context.Context, token string) (*j.Object, error) {
	r, err := c.FetchUsage(ctx, a.host, token, a.fetch)
	if err != nil {
		return nil, err
	}
	if r.Status < 200 || r.Status >= 300 {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, nil
	}
	body, err := c.ReadResponseText(r)
	if err != nil {
		return nil, err
	}
	data, err := z.ParseJSON(body)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	seat, err := c.ProjectSeat(data, now)
	if err != nil {
		return nil, err
	}
	if seat == nil {
		return nil, nil
	}
	return j.NewObject(j.M("fetchedAt", j.Int(now.UnixMilli())), j.M("data", seat)), nil
}

func (a *action) poll(ctx context.Context, code string) (int, any, error) {
	result, err := c.PollGitHubDeviceFlow(ctx, a.host, code, a.fetch)
	if err != nil {
		return a.fail(502, err)
	}
	switch e := field(result, "error"); e {
	case "authorization_pending":
		return 200, j.NewObject(j.M("status", "pending")), nil
	case "slow_down":
		return 200, j.NewObject(j.M("status", "slow_down")), nil
	case "":
	default:
		reason, _ := result.Get("error_description")
		if reason == nil {
			reason = e
		}
		return 400, j.NewObject(j.M("status", "error"), j.M("error", reason)), nil
	}
	token := field(result, "access_token")
	if token == "" {
		return a.fail(500, "Unknown response")
	}
	user, err := c.FetchGitHubUser(ctx, a.host, token, a.fetch)
	if err != nil {
		return a.fail(502, err)
	}
	entry, err := c.ExchangeToken(ctx, a.host, token, a.fetch)
	if err != nil {
		return a.fail(502, err)
	}
	seat, err := a.seat(ctx, token)
	if err != nil {
		slog.Warn("Failed to fetch Copilot seat", "error", err)
	}
	config := j.NewObject(j.M("githubHost", a.host), j.M("githubToken", token), j.M("user", user))
	state := c.EmptyUpstreamState()
	var previous *repo.StoredUpstream
	if a.id != "" {
		previous, err = a.svc.GetStored(ctx, a.id)
		if err != nil {
			return 0, nil, err
		}
		if previous == nil {
			return a.fail(404, "Upstream not found")
		}
		if previous.Kind != "copilot" {
			return a.fail(400, wrongKind)
		}
		old, err := c.ParseUpstreamConfig(previous.Config, nil)
		if err != nil {
			return 0, nil, err
		}
		oldUser, _ := old.Object("user")
		newUser, _ := user.(*j.Object)
		if field(old, "githubHost") == a.host && j.Equal(oldUser.Field("id"), newUser.Field("id")) {
			state, err = c.ReadUpstreamState(previous.State)
			if err != nil {
				return 0, nil, err
			}
		}
	}
	state.Set("copilotToken", entry)
	if seat != nil {
		state.Set("seat", seat)
	}
	if previous != nil {
		at, ok := s.ParseDate(previous.UpdatedAt)
		if !ok {
			return 0, nil, fmt.Errorf("Copilot upstream %s has an invalid updatedAt timestamp", a.id)
		}
		next := previous.UpstreamRecord
		next.Config = config
		next.State = state
		next.UpdatedAt = time.UnixMilli(max(time.Now().UnixMilli(), at.UnixMilli()+1)).UTC().Format("2006-01-02T15:04:05.000Z")
		c.ClearInProcessTokenCache()
		_, err = a.deps.SaveUpstream(ctx, cp.Change{Previous: &previous.UpstreamRecord, PreviousVersion: previous.Version, PreviousModelsCache: previous.ModelsCache, Next: &next, RuntimeLocation: &a.location, Scheduler: a.svc.Scheduler(a.req)})
		if err != nil {
			return 0, nil, err
		}
	}
	return 200, j.NewObject(j.M("status", "complete"), j.M("user", user), j.M("patch", j.NewObject(j.M("config", config), j.M("state", state)))), nil
}

func (a *action) quota(ctx context.Context, token string) (int, any, error) {
	r, err := c.FetchUsage(ctx, a.host, token, a.fetch)
	if err != nil {
		return a.fail(502, err)
	}
	body, err := c.ReadResponseText(r)
	if err != nil {
		return a.fail(502, err)
	}
	if r.Status < 200 || r.Status >= 300 {
		status := r.Status
		if status == 401 || status == 403 {
			status = 502
		}
		return a.fail(status, fmt.Sprintf("GitHub API error: %d %s", r.Status, body))
	}
	data, err := z.ParseJSON(body)
	if err != nil {
		return a.fail(502, err)
	}
	now := time.Now()
	quota, err := c.ProjectUsageResponse(data, now)
	if err != nil {
		return a.fail(502, err)
	}
	if a.id != "" {
		seat, err := c.ProjectSeat(data, now)
		if err != nil {
			return a.fail(502, err)
		}
		if seat != nil {
			if err := c.PutSeat(ctx, a.id, seat, a.repo); err != nil {
				slog.Warn("Failed to persist Copilot seat", "error", err)
			}
		}
		if quota != nil {
			if err := c.PutQuota(ctx, a.id, quota, a.repo); err != nil {
				slog.Warn("Failed to persist Copilot quota", "error", err)
			}
		}
	}
	if quota == nil {
		return 200, nil, nil
	}
	return 200, quota, nil
}
