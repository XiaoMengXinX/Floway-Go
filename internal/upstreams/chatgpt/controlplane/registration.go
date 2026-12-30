package controlplane

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	g "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func normalize(r *s.UpstreamRecord) (any, error) {
	if err := g.AssertRecord(r); err != nil {
		return nil, err
	}
	return r.Config, nil
}

func mergeConfig(previous, patch any) (any, error) {
	config, err := g.ParseConfig(previous)
	if err != nil {
		return nil, err
	}
	return g.PatchIdentityMetadata(config, patch)
}

func validateState(v any) (any, error) {
	if v == j.Undefined {
		v = nil
	}
	if err := shared.AssertState(v); err != nil {
		return nil, err
	}
	return v, nil
}

func importState(v any) (any, error) {
	if v == nil || v == j.Undefined {
		return nil, errors.New("chatgpt upstream is missing state — re-export with current code")
	}
	return validateState(v)
}

func serialize(full bool) cp.RecordSerializer {
	return cp.ObjectSerializer(func(base *j.Object, r *s.UpstreamRecord, _ []j.Value) (*j.Object, error) {
		if err := g.AssertRecord(r); err != nil {
			return nil, err
		}
		if err := shared.AssertState(r.State); err != nil {
			return nil, err
		}
		out := base.ShallowCopy()
		out.Set("kind", g.Kind)
		out.Set("config", cp.CloneValue(r.Config))
		if full {
			out.Set("state", cp.CloneValue(r.State))
			return out, nil
		}
		account := shared.Account(r.State.(*j.Object))
		redacted := j.NewObject()
		for _, key := range []string{"chatgptAccountId", "state", "state_message", "state_updated_at"} {
			redacted.Set(key, account.Field(key))
		}
		redacted.Set("refresh_token_set", cp.HasSecret(account.Field("refresh_token")))
		var token any
		if account.Field("accessToken") == j.Undefined {
			return nil, j.TypeErrorf("Cannot read properties of undefined (reading 'expiresAt')")
		}
		if entry, ok := account.Object("accessToken"); ok {
			token = j.NewObject(j.M("expiresAt", entry.Field("expiresAt")), j.M("refreshedAt", entry.Field("refreshedAt")))
		}
		redacted.Set("accessToken", token)
		out.Set("state", j.NewObject(j.M("accounts", j.NewArray(redacted))))
		return out, nil
	})
}

func blueprint(base *j.Object) *j.Object {
	out := base.ShallowCopy()
	out.Set("kind", g.Kind)
	for _, key := range []string{"config", "state"} {
		out.Set(key, j.NewObject(j.M("accounts", j.NewArray())))
	}
	return out
}

type stateStore struct{ *repo.UpstreamStore }

func (db stateStore) GetByID(ctx context.Context, id string) (*core.VersionedUpstream, error) {
	row, err := db.UpstreamStore.GetByID(ctx, id)
	if err != nil || row == nil {
		return nil, err
	}
	return &core.VersionedUpstream{UpstreamRecord: row.UpstreamRecord, Version: row.Version}, nil
}

func runtimeRepo(db *repo.Repo) *core.RuntimeRepo {
	return &core.RuntimeRepo{Upstreams: stateStore{db.Upstreams}, Metrics: db.UpstreamMetrics}
}

func project(ctx context.Context, r *s.UpstreamRecord, includeQuota bool) (*j.Object, error) {
	out := j.NewObject()
	if !includeQuota {
		return out, nil
	}
	if err := g.AssertRecord(r); err != nil {
		return nil, err
	}
	db, err := repo.Get()
	if err != nil {
		return nil, err
	}
	ref := g.AccountRef{Repo: runtimeRepo(db), UpstreamID: r.ID, AccountID: shared.Account(r.Config.(*j.Object)).Field("chatgptAccountId")}
	quota, err := ref.GetQuota(ctx)
	if err != nil {
		return nil, err
	}
	out.Set("chatgpt_quota", nil)
	if quota != nil {
		out.Set("chatgpt_quota", quota)
	}
	return out, nil
}

var Registration = &cp.Registration{
	Kind: g.Kind, Runtime: g.Registration, CreateBodyFields: []z.Field{z.F("config", z.Unknown()), z.F("state", z.Unknown().ExactOptional())},
	NormalizeConfig: normalize, MergeConfigPatch: mergeConfig, ValidateCreateState: validateState, NormalizeImportState: importState,
	SerializeRedacted: serialize(false), SerializeFull: serialize(true), SerializeBlueprint: blueprint, ProjectResponse: project,
	CreateRoutes: func(deps cp.RouteDeps) http.Handler {
		return NewRoutes(deps, Services{Resolve: cp.ResolveFetcher, Storage: storage})
	},
}
