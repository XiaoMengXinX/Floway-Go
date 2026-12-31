package transfer_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/transfer"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestNamespacedImport(t *testing.T) {
	for _, mode := range []string{"merge", "replace"} {
		t.Run(mode, func(t *testing.T) {
			const plugin = "acme.demo_v2"
			const kind = plugin + ":my-up"
			s := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(
				j.M("bare", true), j.M("random", j.NewArray("0100000000000000", "0200000000000000", "0300000000000000")),
			)})
			var events []string
			s.Resolvers.Background = func(*http.Request) platform.BackgroundScheduler {
				return func(func()) { t.Error("unexpected background refresh") }
			}
			transfer.Register(s.Mux, transfer.Deps{Repo: s.Repo, Registry: s.Registry, Resolvers: s.Resolvers, Now: s.Now,
				WithUpstreamKind: func(ctx context.Context, k string, run func(context.Context) error) error {
					events = append(events, "enter "+k)
					err := run(ctx)
					events = append(events, "leave "+k)
					return err
				},
			})
			data := minimal(t)
			row := upstream("one", kind)
			row.Set("config", j.NewObject(j.M("opaque", j.NewArray(true, nil))))
			row.Set("state", j.NewObject(j.M("token", "original")))
			data.Set("upstreams", j.NewArray(row))
			send := func(status int, want ...string) string {
				t.Helper()
				events = nil
				b, err := j.Encode(j.NewObject(j.M("version", j.Int(40)), j.M("mode", mode), j.M("data", data)))
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/import", bytes.NewReader(b))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("x-floway-admin-key", "admin-secret")
				w := httptest.NewRecorder()
				s.Mux.ServeHTTP(w, req)
				if w.Code != status || !slices.Equal(events, want) {
					t.Fatalf("got %d %s events %v, want %d %v", w.Code, w.Body, events, status, want)
				}
				return w.Body.String()
			}
			model := j.NewObject(j.M("id", "public"), j.M("upstreamModelId", "remote"), j.M("kind", "generation"))
			checkStored := func(config, state j.Value, cached bool) {
				t.Helper()
				u, err := s.Repo.Upstreams.GetByID(t.Context(), "one")
				if err != nil || u == nil || u.Kind != kind || !j.Equal(u.Config, config) || !j.Equal(u.State, state) || (u.ModelsCache.FetchedAt != nil) != cached {
					t.Fatalf("stored upstream = %+v, err = %v", u, err)
				}
				models, err := s.Repo.UpstreamModels.ListByUpstream(t.Context(), "one", "")
				if err != nil || (cached && (len(models) != 1 || !j.Equal(models[0].Model, model))) || (!cached && len(models) != 0) {
					t.Fatalf("models = %v, err = %v", models, err)
				}
			}
			const enter, leave = "enter " + kind, "leave " + kind
			send(200, enter, leave, enter, leave)
			checkStored(row.Field("config"), row.Field("state"), false)

			reg := &cp.Registration{
				Kind: kind,
				Runtime: &core.Registration{
					Kind: kind, CatalogMode: shared.LocalManualCatalog,
					ProjectManualModels: func(*shared.UpstreamRecord, []shared.ModelConfig) ([]shared.Model, error) {
						events = append(events, "project")
						return []shared.Model{model}, nil
					},
				},
				NormalizeImportState: func(j.Value) (j.Value, error) {
					events = append(events, "state")
					return "normalized", nil
				},
				NormalizeImportConfig: func(u *shared.UpstreamRecord) (j.Value, error) {
					events = append(events, "config")
					if u.Config != "valid" {
						return nil, errors.New("invalid plugin config")
					}
					return "accepted", nil
				},
			}
			if _, err := s.Registry.SetPluginOverlay(plugin, []*cp.Registration{reg}); err != nil {
				t.Fatal(err)
			}
			if _, err := core.Registry.SetPluginOverlay(plugin, []*core.Registration{reg.Runtime}); err != nil {
				t.Fatal(err)
			}
			if body := send(400, enter, "state", "config", leave); body != `{"error":"invalid upstreams at index 0: invalid plugin config"}` {
				t.Fatal(body)
			}
			checkStored(row.Field("config"), row.Field("state"), false)
			row.Set("config", "valid")
			send(200, enter, "state", "config", leave, enter, "project", leave)
			checkStored("accepted", "normalized", true)

			if _, err := s.Registry.ClearPluginOverlay(plugin); err != nil {
				t.Fatal(err)
			}
			if _, err := core.Registry.ClearPluginOverlay(plugin); err != nil {
				t.Fatal(err)
			}
			row.Set("config", "opaque")
			send(200, enter, leave, enter, leave)
			checkStored("opaque", row.Field("state"), mode == "merge")
		})
	}
}
