// Package usageapi connects record-only usage routes to the gateway.
package usageapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type Resolver func(context.Context, cp.FetcherOptions) (httpx.Fetcher, *core.RuntimeRepo, error)

type store struct{ *repo.UpstreamStore }

func (s store) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	row, err := s.UpstreamStore.GetByID(ctx, id)
	if err != nil || row == nil {
		return nil, err
	}
	return &core.VersionedUpstream{UpstreamRecord: row.UpstreamRecord, Version: row.Version}, nil
}

func Resolve(ctx context.Context, opts cp.FetcherOptions) (httpx.Fetcher, *core.RuntimeRepo, error) {
	f, err := cp.ResolveFetcher(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	db, err := repo.Get()
	if err != nil {
		return nil, nil, err
	}
	return f, &core.RuntimeRepo{Upstreams: store{db.Upstreams}, Metrics: db.UpstreamMetrics}, nil
}

func options(record *j.Object, id string) cp.FetcherOptions {
	location := gwruntime.GetRuntimeLocation()
	opts := cp.FetcherOptions{RuntimeLocation: &location}
	if id != "" {
		opts.UpstreamID = &id
	}
	if list, ok := record.Array("proxy_fallback_list"); ok {
		opts.Override = make([]s.ProxyFallbackEntry, list.Len())
		for i, v := range list.All() {
			item := v.(*j.Object)
			opts.Override[i].ID, _ = item.String("id")
			colos, _ := item.Array("colos")
			for _, value := range colos.All() {
				opts.Override[i].Colos = append(opts.Override[i].Colos, value.(string))
			}
		}
	}
	return opts
}

type Route struct {
	Kind, WrongKind string
	ParseConfig     func(any) (*j.Object, error)
	Refresh         func(context.Context, string, *j.Object, httpx.Fetcher, *core.RuntimeRepo) (int, *j.Object)
}

func Failure(status int, err error) (int, *j.Object) {
	msg, _ := cp.UpstreamErrorMessage(err)
	return status, j.NewObject(j.M("error", msg))
}

func (route Route) run(r *http.Request, deps cp.RouteDeps, resolve Resolver) (int, *j.Object) {
	ctx := r.Context()
	raw, err := z.ReadJSONBody(r)
	if err != nil {
		return Failure(400, err)
	}
	data, err := z.Parse(ctx, cp.RecordOnlyBody, raw)
	if err != nil {
		var invalid *z.Error
		if errors.As(err, &invalid) {
			return Failure(400, errors.New(invalid.FirstMessage()))
		}
		return Failure(400, err)
	}
	record, _ := data.(*j.Object).Object("record")
	id, _ := record.String("id")
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return Failure(500, err)
	}
	subject := j.NewObject(j.M("id", j.Int(user.ID)), j.M("username", user.Username), j.M("isAdmin", user.IsAdmin))
	if status, msg := deps.FullUpstreamActionError(subject, id); status != 0 {
		return Failure(status, errors.New(msg))
	}
	if record.Field("kind") != route.Kind {
		return Failure(400, errors.New(route.WrongKind))
	}
	config, err := route.ParseConfig(record.Field("config"))
	if err != nil {
		return Failure(400, err)
	}
	fetch, repo, err := resolve(ctx, options(record, id))
	if err != nil {
		return Failure(400, err)
	}
	return route.Refresh(context.WithoutCancel(ctx), id, config, fetch, repo)
}

func (route Route) Handler(deps cp.RouteDeps, resolve Resolver) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /usage", func(w http.ResponseWriter, r *http.Request) {
		status, body := route.run(r, deps, resolve)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(common.JSONText(body)))
	})
	return mux
}
