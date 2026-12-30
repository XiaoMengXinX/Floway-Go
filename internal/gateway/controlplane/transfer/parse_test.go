package transfer_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/transfer"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func upstream(id, kind string) *j.Object {
	return j.NewObject(
		j.M("kind", kind), j.M("id", id), j.M("name", id), j.M("enabled", true),
		j.M("sort_order", j.Int(1)), j.M("usage_refresh_interval_minutes", j.Int(0)),
		j.M("created_at", "a"), j.M("updated_at", "b"), j.M("option_overrides", j.NewObject()),
		j.M("hue", j.Int(1)), j.M("config", j.NewObject()),
	)
}

func TestImportLeases(t *testing.T) {
	t.Parallel()
	var calls []string
	registration := func(kind string) *cp.Registration {
		return &cp.Registration{Kind: kind,
			ValidateManualModels: func(v j.Value) ([]shared.ModelConfig, error) {
				if v != j.Undefined {
					t.Fatal("expected missing manual_models")
				}
				calls = append(calls, "models")
				return []shared.ModelConfig{}, nil
			},
			NormalizeImportState: func(v j.Value) (j.Value, error) {
				calls = append(calls, "state")
				return "normalized", nil
			},
			NormalizeImportConfig: func(u *shared.UpstreamRecord) (j.Value, error) {
				calls = append(calls, u.ID)
				return u.Config, nil
			},
		}
	}
	registry, err := cp.NewRegistry(registration("a"), registration("b"))
	if err != nil {
		t.Fatal(err)
	}
	lease := func(ctx context.Context, kind string, run func(context.Context) error) error {
		calls = append(calls, "enter "+kind)
		err := run(ctx)
		calls = append(calls, "leave "+kind)
		return err
	}
	input := minimal(t)
	input.Set("upstreams", j.NewArray(upstream("first", "a"), upstream("second", "b"), upstream("third", "a")))
	data, err := transfer.ParseImportData(t.Context(), input, registry, lease)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"enter a", "models", "state", "first", "models", "state", "third", "leave a", "enter b", "models", "state", "second", "leave b"}
	if !slices.Equal(calls, want) {
		t.Fatalf("lease calls %v", calls)
	}
	for i, id := range []string{"first", "second", "third"} {
		u := data.Upstreams[i]
		if u.Record.ID != id || u.Record.State != "normalized" || u.ManualModels == nil {
			t.Fatalf("upstream %d: %+v", i, u)
		}
	}
}

func TestImportLeaseCancellation(t *testing.T) {
	t.Parallel()
	input := minimal(t)
	input.Set("upstreams", j.NewArray(upstream("first", "a"), upstream("second", "b")))
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("lease cancelled")
	var kinds []string
	lease := func(ctx context.Context, kind string, run func(context.Context) error) error {
		kinds = append(kinds, kind)
		cancel(cause)
		return context.Cause(ctx)
	}
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	data, err := transfer.ParseImportData(ctx, input, registry, lease)
	if data != nil || !errors.Is(err, cause) || !slices.Equal(kinds, []string{"a"}) {
		t.Fatalf("data=%v, error=%v, leases=%v", data, err, kinds)
	}
}

func TestUnknownKindCopiesNestedValues(t *testing.T) {
	t.Parallel()
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	input := minimal(t)
	u := upstream("one", "offline")
	config := j.NewArray(j.NewObject(j.M("nested", true)))
	state := j.NewObject(j.M("nested", j.NewArray("before")))
	u.Set("config", config)
	u.Set("state", state)
	input.Set("upstreams", j.NewArray(u))
	data, err := transfer.ParseImportData(t.Context(), input, registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	config.At(0).(*j.Object).Set("nested", false)
	state.Field("nested").(*j.Array).Set(0, "after")
	r := data.Upstreams[0].Record
	if r.Config.(*j.Array).At(0).(*j.Object).Field("nested") != true || r.State.(*j.Object).Field("nested").(*j.Array).At(0) != "before" {
		t.Fatal("mutating the input also changed the imported record")
	}
}

func TestImportIDBeyondSafeInteger(t *testing.T) {
	input := minimal(t)
	users, _ := input.Array("users")
	users.At(0).(*j.Object).Set("id", j.Int(1<<53))
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	_, err = transfer.ParseImportData(t.Context(), input, registry, nil)
	if err == nil || err.Error() != "invalid users: payload must include user 1 (the primary administrator)" {
		t.Fatalf("unexpected import error: %v", err)
	}
}

func TestLargeImportIDDiagnostics(t *testing.T) {
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ids  []float64
		want string
	}{
		{[]float64{1 << 63}, "invalid users: payload must include user 1 (the primary administrator)"},
		{[]float64{1, 1 << 60, 1 << 60}, "invalid users at index 2: duplicate user id 1152921504606847000"},
		{[]float64{1 << 63, 1 << 64, 1 << 64}, "invalid users at index 2: duplicate user id 18446744073709552000"},
	} {
		input := minimal(t)
		users, _ := input.Array("users")
		rows := j.NewArray()
		for _, id := range tc.ids {
			row := users.At(0).(*j.Object).ShallowCopy()
			row.Set("id", j.Float(id))
			rows.Append(row)
		}
		input.Set("users", rows)
		if _, err := transfer.ParseImportData(t.Context(), input, registry, nil); err == nil || err.Error() != tc.want {
			t.Errorf("%v: %v", tc.ids, err)
		}
	}
}

func TestImportNullPluginHooks(t *testing.T) {
	for _, hook := range []string{"normalizeImportState", "validateManualModels"} {
		t.Run(hook, func(t *testing.T) {
			reg, err := host.Registration(j.NewObject(j.M("kind", "zz"), j.M("runtime", j.NewObject()), j.M(hook, nil)))
			if err != nil {
				t.Fatal(err)
			}
			registry, err := cp.NewRegistry(reg)
			if err != nil {
				t.Fatal(err)
			}
			input := minimal(t)
			input.Set("upstreams", j.NewArray(upstream("up_zz", reg.Kind)))
			want := "invalid upstreams at index 0: registration." + hook + " is not a function"
			if _, err := transfer.ParseImportData(t.Context(), input, registry, nil); err == nil || err.Error() != want {
				t.Fatalf("want %q, got %v", want, err)
			}
		})
	}
}

func TestImportPluginThrowsNull(t *testing.T) {
	registry, err := cp.NewRegistry(&cp.Registration{Kind: "demo", NormalizeConfig: func(*shared.UpstreamRecord) (any, error) { return nil, &pipeline.Thrown{Value: nil} }})
	if err != nil {
		t.Fatal(err)
	}
	input := minimal(t)
	input.Set("upstreams", j.NewArray(upstream("first", "demo")))
	if _, err := transfer.ParseImportData(t.Context(), input, registry, nil); err == nil || err.Error() != "invalid upstreams at index 0: null" {
		t.Fatal(err)
	}
}

func TestImportLargeIDRoundTrip(t *testing.T) {
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	input := minimal(t)
	users, _ := input.Array("users")
	row := users.At(0).(*j.Object).ShallowCopy()
	row.Set("id", j.Float(1<<63))
	users.Append(row)
	data, err := transfer.ParseImportData(t.Context(), input, registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	normalized, _ := data.Object().Array("users")
	if got := normalized.At(users.Len() - 1).(*j.Object).Field("id"); got != j.Float(1<<63) {
		t.Fatalf("id=%v", got)
	}
}

func TestImportV40UnicodeNames(t *testing.T) {
	name := strings.Repeat("😀", 64)
	save := j.NewObject(j.M("site_name", name), j.M("public_origin", nil), j.M("offload_large_request_fields", nil))
	saved, err := z.Parse(t.Context(), schemas.SiteSettingsBody, save)
	if err != nil {
		t.Fatal(err)
	}
	input := minimal(t)
	site, _ := input.Object("siteSettings")
	site.Set("siteName", saved.(*j.Object).Field("site_name"))
	sso, _ := input.Object("singleSignOn")
	sso.Set("providerName", " "+name+" ")
	input.Set("passkeys", j.NewArray(j.NewObject(
		j.M("id", "key"), j.M("userId", j.Int(1)), j.M("name", " "+name+" "), j.M("publicKey", "pk"),
		j.M("counter", j.Int(0)), j.M("deviceType", "singleDevice"), j.M("backedUp", false),
		j.M("transports", j.NewArray()), j.M("aaguid", ""), j.M("createdAt", "time"), j.M("lastUsedAt", nil),
	)))
	body := j.NewObject(j.M("version", j.Int(40)), j.M("mode", "replace"), j.M("data", input))
	parsed, err := z.Parse(t.Context(), schemas.ImportBody, body)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	data, err := transfer.ParseImportData(t.Context(), parsed.(*j.Object).Field("data"), registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if data.SiteSettings.SiteName == nil || *data.SiteSettings.SiteName != name || data.SingleSignOn.ProviderName != name || len(data.Passkeys) != 1 || data.Passkeys[0].Name != name {
		t.Fatalf("unexpected imported names: %v", data.Object())
	}
}

func TestParsedImportShape(t *testing.T) {
	registry, err := cp.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	data, err := transfer.ParseImportData(t.Context(), minimal(t), registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	obj := data.Object()
	want := []string{"users", "externalIdentities", "passkeys", "userPreferences", "groups", "accessRecords", "apiKeys", "upstreams", "proxies", "usage", "searchUsage", "upstreamMetrics", "performance", "performanceIncluded", "searchConfig", "siteSettings", "singleSignOn", "clientSettings"}
	if !slices.Equal(obj.Keys(), want) {
		t.Fatalf("import fields %v", obj.Keys())
	}
	if rows, ok := obj.Array("performance"); !ok || rows.Len() != 0 {
		t.Fatalf("performance = %v", obj.Field("performance"))
	}
}
