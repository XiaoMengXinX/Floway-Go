package cptest

import (
	"context"
	"errors"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	azure "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/azure/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	custom "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/controlplane"
	kimi "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/controlplane"
	ollama "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama/controlplane"
	vertex "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/controlplane"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func stubConfig(record *shared.UpstreamRecord) (j.Value, error) {
	raw, _ := record.Config.(*j.Object)
	base, _ := raw.String("baseUrl")
	if base == "" {
		return nil, errors.New("Malformed stub upstream config: baseUrl must be a non-empty string")
	}
	config := j.NewObject(j.M("baseUrl", base))
	if key, ok := raw.String("apiKey"); ok {
		config.Set("apiKey", key)
	}
	return config, nil
}

func stubState(value j.Value) (j.Value, error) {
	if value == nil || value == j.Undefined {
		return nil, nil
	}
	raw, _ := value.(*j.Object)
	token, ok := raw.String("token")
	if !ok {
		return nil, errors.New("state.token must be a string")
	}
	return j.NewObject(j.M("token", token)), nil
}

func stubModels(ctx context.Context, record *shared.UpstreamRecord, req core.ModelsRequest) ([]shared.Model, error) {
	normalized, err := stubConfig(record)
	if err != nil {
		return nil, err
	}
	config := normalized.(*j.Object)
	base, _ := config.String("baseUrl")
	key, _ := config.String("apiKey")
	return core.FetchUpstreamModels(func() (*httpx.Response, error) {
		return req.Fetcher(ctx, base+"/models", httpx.FetchInit{Method: "GET", Headers: []httpx.HeaderLine{{Name: "authorization", Value: "Bearer " + key}}})
	}, func(v j.Value) ([]shared.Model, bool, error) {
		obj, _ := v.(*j.Object)
		data, ok := obj.Array("data")
		if !ok {
			return nil, false, nil
		}
		models := make([]shared.Model, data.Len())
		for i, m := range data.All() {
			models[i], _ = m.(*j.Object)
		}
		return models, true, nil
	})
}

func stubSerialize(redacted bool) cp.RecordSerializer {
	return func(base *j.Object, record *shared.UpstreamRecord, _ []j.Value) (*j.Object, error) {
		config, err := stubConfig(record)
		if err != nil {
			return nil, err
		}
		state := record.State
		if redacted {
			c := config.(*j.Object)
			config = j.NewObject(j.M("baseUrl", c.Field("baseUrl")), j.M("apiKeySet", cp.HasSecret(c.Field("apiKey"))))
			if state != nil {
				state = j.NewObject(j.M("tokenSet", true))
			}
		}
		out := base.ShallowCopy()
		out.Set("kind", "stub")
		out.Set("config", config)
		out.Set("state", state)
		return out, nil
	}
}
func (s *Scenario) stub() *cp.Registration {
	return &cp.Registration{
		Kind:             "stub",
		Runtime:          &core.Registration{Kind: "stub", CatalogMode: shared.RemoteCatalog, DefaultOptions: j.NewObject(), GetModels: stubModels},
		CreateBodyFields: []z.Field{z.F("config", z.Object(z.F("baseUrl", z.String()), z.F("apiKey", z.String().ExactOptional()))), z.F("state", z.Unknown().ExactOptional())},
		NormalizeConfig:  stubConfig, ValidateCreateState: stubState, NormalizeImportState: stubState,
		StateSurvivesConfigChange: func(previous, next j.Value) (bool, error) {
			return previous.(*j.Object).Field("baseUrl") == next.(*j.Object).Field("baseUrl"), nil
		},
		SerializeRedacted: stubSerialize(true), SerializeFull: stubSerialize(false),
		SerializeBlueprint: func(base *j.Object) *j.Object {
			out := base.ShallowCopy()
			out.Set("kind", "stub")
			out.Set("config", j.NewObject(j.M("baseUrl", ""), j.M("apiKey", "")))
			out.Set("state", nil)
			return out
		},
		ProjectResponse: func(_ context.Context, record *shared.UpstreamRecord, include bool) (*j.Object, error) {
			var quota j.Value
			if include {
				quota = j.NewObject(j.M("of", record.ID))
			}
			return j.NewObject(j.M("quota", quota)), nil
		},
		CreateRoutes: s.stubRoutes,
	}
}

func (s *Scenario) stubRoutes(deps cp.RouteDeps) http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, h gwruntime.Handler) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Stub", "1")
			if err := h(w, r); err != nil {
				s.Mux.OnError(w, r, err)
			}
		})
	}
	handle("GET /whoami", func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		user, err := gwruntime.UserFromContext(ctx)
		if err != nil {
			return err
		}
		method, _ := gwruntime.AuthMethodFromContext(ctx)
		var session, key j.Value
		if id := gwruntime.SessionIDFromContext(ctx); id != "" {
			session = id
		}
		if k, err := gwruntime.APIKeyFromContext(ctx); err == nil {
			key = k.ID
		}
		settings, _ := gwruntime.ClientSettingsFromContext(ctx)
		return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("userId", j.Int(user.ID)), j.M("authMethod", method), j.M("sessionId", session), j.M("apiKeyId", key), j.M("hasClientSettings", settings != nil)))
	})
	handle("GET /fail", func(http.ResponseWriter, *http.Request) error { return errors.New("stub route failed") })
	handle("POST /check", routing.JSON(z.LooseObject(), func(w http.ResponseWriter, r *http.Request, body *j.Object) error {
		user, err := gwruntime.UserFromContext(r.Context())
		if err != nil {
			return err
		}
		id, _ := body.String("id")
		subject := j.NewObject(j.M("id", j.Int(user.ID)), j.M("isAdmin", user.IsAdmin), j.M("username", user.Username))
		if status, msg := deps.FullUpstreamActionError(subject, id); status != 0 {
			return gwruntime.WriteError(w, r, status, msg)
		}
		return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
	}))
	handle("POST /set-token", routing.JSON(z.LooseObject(), func(w http.ResponseWriter, r *http.Request, body *j.Object) error {
		id, _ := body.String("id")
		record, err := s.Repo.Upstreams.GetByID(r.Context(), id)
		if err != nil {
			return err
		}
		next := record.UpstreamRecord
		next.State = j.NewObject(j.M("token", body.Field("token")))
		if deps.SaveUpstream == nil {
			s.c.Fatal("set-token requires RouteDeps.SaveUpstream")
		}
		saved, err := deps.SaveUpstream(r.Context(), cp.Change{
			Previous: &record.UpstreamRecord, PreviousVersion: record.Version, PreviousModelsCache: record.ModelsCache,
			Next: &next, Scheduler: s.Schedule,
		})
		if err != nil {
			return err
		}
		return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("state", saved.State)))
	}))
	return mux
}

func (s *Scenario) initRegistry() {
	previousRepo, _ := repo.Get()
	repo.Init(s.Repo)
	previousRuntime := core.Registry
	core.Registry = shared.NewLayeredRegistry[*core.Registration]("Upstream", "upstreamRegistry")
	s.c.Cleanup(func() { repo.Init(previousRepo); core.Registry = previousRuntime })
	registrations := []*cp.Registration{custom.Registration, azure.Registration, ollama.Registration, s.stub()}
	if s.c.Raw.Field("builtin") == true {
		registrations = []*cp.Registration{custom.Registration, azure.Registration, vertex.Registration, kimi.Registration, ollama.Registration}
	}
	var err error
	s.Registry, err = cp.NewRegistry(registrations...)
	if err != nil {
		s.c.Fatal(err)
	}
	for _, reg := range registrations {
		if err = core.Registry.RegisterBuiltin(reg.Runtime); err != nil {
			s.c.Fatal(err)
		}
	}
	versions := map[string]*cp.Registration{}
	var count int64
	s.Overlay = func(value j.Value) error {
		if value == nil {
			_, err := s.Registry.ClearPluginOverlay("fixture")
			return err
		}
		version := value.(string)
		if versions[version] == nil {
			versions[version] = &cp.Registration{Kind: "stub", CreateRoutes: func(cp.RouteDeps) http.Handler {
				count++
				instance := count
				mux := http.NewServeMux()
				mux.HandleFunc("GET /revision", func(w http.ResponseWriter, r *http.Request) {
					user, _ := gwruntime.UserFromContext(r.Context())
					_ = gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("version", version), j.M("instance", j.Int(instance)), j.M("userId", j.Int(user.ID))))
				})
				return mux
			}}
		}
		_, err := s.Registry.SetPluginOverlay("fixture", []*cp.Registration{versions[version]})
		return err
	}
}
