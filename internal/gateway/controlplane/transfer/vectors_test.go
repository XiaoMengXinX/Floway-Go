package transfer_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/accounts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/transfer"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	opts := testvec.Options{Markers: cptest.Markers}
	files, err := filepath.Glob("testdata/vectors/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("vector files: %v", err)
	}
	var parsers []string
	for _, file := range files {
		switch filepath.Base(file) {
		case "parseImportData.json", "jsonValues.json":
			parsers = append(parsers, file)
		default:
			testvec.RunFile(t, file, opts, route)
		}
	}
	t.Run("parser", func(t *testing.T) {
		base := minimal(t)
		registry := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject(j.M("bare", true))}).Registry
		opts.Parallel = true
		for _, file := range parsers {
			testvec.RunFile(t, file, opts, func(c *testvec.Case) {
				input := base.ShallowCopy()
				raw, _ := c.Raw.Array("args")
				overrides := raw.At(0).(*j.Object)
				if omitted, ok := overrides.Array("$omit"); ok {
					for _, key := range omitted.All() {
						input.Delete(key.(string))
					}
					overrides.Delete("$omit")
				}
				patch := c.JSArg(0).(*j.Object)
				input.Assign(patch)
				data, err := transfer.ParseImportData(c.Context(), input, registry, nil)
				if err != nil {
					c.Check(j.NewObject(j.M("type", "invalid"), j.M("error", err.Error())), nil)
					return
				}
				normalized := data.Object()
				subset := j.NewObject()
				for key, value := range normalized.All() {
					if patch.Has(key) {
						subset.Set(key, value)
					}
				}
				c.Check(j.NewObject(j.M("type", "ok"), j.M("data", subset)), nil)
			})
		}
	})
}

func minimal(t *testing.T) *j.Object {
	t.Helper()
	b, err := os.ReadFile("../testdata/import-minimal.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := j.Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	return value.(*j.Object)
}

func route(c *testvec.Case) {
	s := cptest.New(c)
	accounts.Register(s.Mux, accounts.Deps{Repo: s.Repo, Now: s.Now, UUID: s.UUID, Random: s.Random, Token: s.Token, NotifyDisabled: s.NotifyDisabled})
	transfer.Register(s.Mux, transfer.Deps{
		Repo: s.Repo, Registry: s.Registry, Resolvers: s.Resolvers, Now: s.Now, NotifyDisabled: s.NotifyDisabled,
		Log:              func(msg string, err error) { s.Log(msg, err) },
		WithUpstreamKind: func(ctx context.Context, _ string, run func(context.Context) error) error { return run(ctx) },
	})
	s.Run(c)
}
