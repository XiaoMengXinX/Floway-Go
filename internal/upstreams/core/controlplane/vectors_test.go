package controlplane

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, testvec.Handlers{
		"isRecord":  func(c *testvec.Case) { c.Check(IsRecord(c.Arg(0)), nil) },
		"hasSecret": func(c *testvec.Case) { c.Check(HasSecret(c.Arg(0)), nil) },
		"cloneValue": func(c *testvec.Case) {
			input := c.JSArg(0)
			got := CloneValue(input)
			if obj, ok := got.(*jsonx.Object); ok {
				if obj == input || !reflect.DeepEqual(obj.Keys(), input.(*jsonx.Object).Keys()) {
					c.Fatal("clone lost own properties or shares identity")
				}
			}
			c.CheckJS(got)
		},
		"statelessUpstream": func(c *testvec.Case) {
			obj := testvec.Arg[*jsonx.Object](c, 0)
			record := &shared.UpstreamRecord{State: obj.Field("state")}
			record.ID, _ = obj.String("id")
			record.Kind, _ = obj.String("kind")
			c.Check(StatelessUpstream(record))
		},
		"upstreamErrorMessage": func(c *testvec.Case) {
			v := c.Arg(0)
			if e, ok := v.(*testvec.Error); ok {
				v = errors.New(e.Message)
			}
			c.Check(UpstreamErrorMessage(v))
		},
		"createUpstreamControlPlaneRegistry": testRegistry,
		"defineUpstreamControlPlaneRegistration": func(c *testvec.Case) {
			entry := &Registration{Kind: "custom"}
			registry, err := NewRegistry(entry)
			if err != nil {
				c.Fatal(err)
			}
			actual, err := registry.Get(entry.Kind)
			c.Check(actual == entry, err)
		},
		"validateCreateUpstreamBody":   testCreateBody,
		"resolveControlPlaneFetcher":   testFetcher,
		"optionOverridesSchema":        zodtest.SafeParse(OptionOverridesSchema),
		"disabledPublicModelIdsSchema": zodtest.SafeParse(DisabledPublicModelIDsSchema),
		"modelEndpointsSchema":         zodtest.SafeParse(ModelEndpointsSchema),
		"generationSchema":             zodtest.SafeParse(GenerationSchema),
		"limitsSchema":                 zodtest.SafeParse(LimitsSchema),
		"upstreamModelSchema":          zodtest.SafeParse(UpstreamModelSchema),
		"proxyFallbackListSchema":      zodtest.SafeParse(ProxyFallbackListSchema),
		"modelPrefixSchema":            zodtest.SafeParse(ModelPrefixSchema),
		"upstreamHueSchema":            zodtest.SafeParse(UpstreamHueSchema),
		"upstreamBaseFields":           zodtest.SafeParse(zodx.Object(UpstreamBaseFields...)),
		"upstreamRecordEnvelope":       zodtest.SafeParse(UpstreamRecordEnvelope),
		"recordOnlyBody":               zodtest.SafeParse(RecordOnlyBody),
		"oauthAuthorizeUrlBody":        zodtest.SafeParse(OAuthAuthorizeURLBody),
	})
}

func testRegistry(c *testvec.Case) {
	entry := &Registration{Kind: "copilot"}
	switch c.Field("name") {
	case "bad kind":
		_, err := NewRegistry(&Registration{Kind: "Bad_Kind"})
		c.Check(nil, err)
	case "same object twice":
		registry, err := NewRegistry(entry, entry)
		if err != nil {
			c.Fatal(err)
		}
		c.Check(registry.Kinds(), nil)
	case "duplicate kind":
		_, err := NewRegistry(entry, &Registration{Kind: entry.Kind})
		c.Check(nil, err)
	case "unknown kind":
		registry, err := NewRegistry(entry)
		if err != nil {
			c.Fatal(err)
		}
		_, err = registry.Get("zz")
		c.Check(nil, err)
	case "subscribe fires once per overlay change, not after unsubscribe":
		registry, err := NewRegistry(entry)
		if err != nil {
			c.Fatal(err)
		}
		count := 0
		unsub := registry.Subscribe(&shared.Listener{Notify: func() error { count++; return nil }})
		if _, err := registry.SetPluginOverlay("plugin", []*Registration{{Kind: "custom"}}); err != nil {
			c.Fatal(err)
		}
		unsub()
		if _, err := registry.ClearPluginOverlay("plugin"); err != nil {
			c.Fatal(err)
		}
		expected, _ := c.Raw.Object("result")
		c.Diff("notified", expected.Field("notified"), count)
		methods := reflect.TypeFor[Registry]()
		names, _ := expected.Array("keys")
		if methods.NumMethod() != names.Len() {
			c.Fatal("registry surface size")
		}
		for _, name := range names.All() {
			key := name.(string)
			if key == "getPluginOwner" {
				key = "pluginOwner"
			}
			if _, ok := methods.MethodByName(strings.ToUpper(key[:1]) + key[1:]); !ok {
				c.Errorf("missing %s", name)
			}
		}
	default:
		c.Fatal("unknown registry scenario")
	}
}

func testCreateBody(c *testvec.Case) {
	reg := func(kind, mode string) *Registration {
		return &Registration{Kind: kind, CreateBodyFields: []zodx.Field{zodx.F("config", zodx.Object(zodx.F("mode", zodx.Literal(mode))))}}
	}
	registry, err := NewRegistry(reg("copilot", "builtin"), reg("custom", "c"))
	if err != nil {
		c.Fatal(err)
	}
	if c.Arg(0) == "overlay" {
		if _, err := registry.SetPluginOverlay("plugin", []*Registration{reg("copilot", "plugin"), reg("acme-ai", "plugin")}); err != nil {
			c.Fatal(err)
		}
	}
	data, err := ValidateCreateUpstreamBody(c.Context(), registry, c.JSArg(1))
	result := jsonx.NewObject(jsonx.M("ok", err == nil))
	if err != nil {
		result.Set("error", err.Error())
	} else {
		result.Set("data", data)
	}
	c.Check(result, nil)
}
