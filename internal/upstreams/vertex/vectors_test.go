package vertex_test

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	vt "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/vendortest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/vertex/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func TestVectors(t *testing.T) {
	vertex.ResetTokenCache()
	arg := func(c *testvec.Case) string { return testvec.Arg[string](c, 0) }
	parsed := func(c *testvec.Case, p vertex.ParsedConfig, err error) {
		c.Check(jsonx.NewObject(jsonx.M("config", p.Config), jsonx.M("credentials", p.Credentials)), err)
	}
	reg := cp.Registration
	handlers := testvec.Handlers{
		"constants":                       constants,
		"stagePorts":                      func(c *testvec.Case) { c.Check(vt.Ports(vertex.AuthenticateRequestDef), nil) },
		"VERTEX_DEFAULT_OPTIONS":          func(c *testvec.Case) { c.Check(vertex.DefaultOptions, nil) },
		"VERTEX_GENERATION_ENDPOINT_KEYS": func(c *testvec.Case) { c.Check(shared.GenerationEndpointKeys, nil) },
		"isVertexEndpointKey":             func(c *testvec.Case) { c.Check(shared.IsEndpointKey(arg(c)), nil) },
		"splitVertexModelId": func(c *testvec.Case) {
			p := shared.SplitModelID(arg(c))
			var publisher any = jsonx.Undefined
			if p.HasPublisher {
				publisher = p.Publisher
			}
			out := jsonx.NewObject()
			out.Set("publisher", publisher)
			out.Set("model", p.Model)
			c.Check(out, nil)
		},
		"isValidVertexModelId":     func(c *testvec.Case) { c.Check(shared.IsValidModelID(arg(c)), nil) },
		"isAnthropicVertexModelId": func(c *testvec.Case) { c.Check(shared.IsAnthropicModelID(arg(c)), nil) },
		"assertAnthropicPublisher": func(c *testvec.Case) { c.Check(shared.AssertAnthropicPublisher(arg(c))) },
		"assertVertexManualModel":  func(c *testvec.Case) { c.Check(jsonx.Undefined, shared.AssertManualModel(vt.Arg(c, 0))) },
		"parseVertexCredentials": func(c *testvec.Case) {
			raw, ok := c.Arg(0).(string)
			if !ok {
				raw = "undefined"
			}
			c.Check(vertex.ParseCredentials(raw))
		},
		"credentialsProjectId": func(c *testvec.Case) {
			id := vertex.CredentialsProjectID(vt.Arg(c, 0))
			if id == "" {
				c.Check(jsonx.Undefined, nil)
			} else {
				c.Check(id, nil)
			}
		},
		"credentialsRequestHeaders": func(c *testvec.Case) {
			c.Check(coretest.Value(vertex.CredentialsRequestHeaders(vt.Arg(c, 0), testvec.Arg[string](c, 1))), nil)
		},
		"parseVertexUpstreamConfig": func(c *testvec.Case) { p, err := vertex.ParseUpstreamConfig(c.JSArg(0)); parsed(c, p, err) },
		"parseVertexUpstreamSnapshot": func(c *testvec.Case) {
			p, err := vertex.ParseUpstreamSnapshot(vt.Snapshot(vt.Arg(c, 0)))
			parsed(c, p, err)
		},
		"parseVertexUpstreamRecord": func(c *testvec.Case) {
			raw := vt.Arg(c, 0)
			record, creds, err := vertex.ParseUpstreamRecord(vt.Record(raw))
			if err != nil {
				c.Check(nil, err)
				return
			}
			out := raw.ShallowCopy()
			out.Set("config", record.Config)
			c.Check(jsonx.NewObject(jsonx.M("record", out), jsonx.M("credentials", creds)), nil)
		},
		"assertVertexUpstreamRecord":      vt.AssertRecord(vertex.AssertUpstreamRecord),
		"vertexStateSurvivesConfigChange": func(c *testvec.Case) { c.Check(vertex.StateSurvivesConfigChange(c.Arg(0), c.Arg(1))) },
		"validateVertexManualModels":      func(c *testvec.Case) { c.Check(reg.ValidateManualModels(c.JSArg(0))) },
		"readVertexUpstreamState":         func(c *testvec.Case) { s, err := vertex.ReadUpstreamState(c.JSArg(0)); c.Check(s.Value(), err) },
		"vertexGeminiUrl": func(c *testvec.Case) {
			c.Check(vertex.GeminiURL(vt.Arg(c, 0), testvec.Arg[string](c, 1), testvec.Arg[string](c, 2)))
		},
		"vertexAnthropicMessagesUrl":     func(c *testvec.Case) { c.Check(vertex.AnthropicMessagesURL(vt.Arg(c, 0), testvec.Arg[string](c, 1))) },
		"vertexAnthropicCountTokensUrl":  func(c *testvec.Case) { c.Check(vertex.AnthropicCountTokensURL(vt.Arg(c, 0)), nil) },
		"vertexOpenAIChatCompletionsUrl": func(c *testvec.Case) { c.Check(vertex.OpenAIChatCompletionsURL(vt.Arg(c, 0)), nil) },
		"vertexDecisionsUrl":             func(c *testvec.Case) { c.Check(vertex.DecisionsURL(vt.Arg(c, 0)), nil) },
		"projectVertexModels": func(c *testvec.Case) {
			r, manual := vt.Record(vt.Arg(c, 0)), vt.Manual(c.Arg(1))
			c.Check(vertex.Registration.ProjectManualModels(r, manual))
			c.Check(vertex.Registration.GetModels(c.Context(), r, core.ModelsRequest{ManualModels: manual}))
		},
		"vertexConfigSchema":                zodtest.SafeParse(cp.ConfigSchema),
		"vertexManualModelsSchema":          zodtest.SafeParse(cp.ManualModelsSchema),
		"normalizeConfig":                   func(c *testvec.Case) { c.Check(reg.NormalizeConfig(vt.Record(vt.Arg(c, 0)))) },
		"stateSurvivesConfigChange":         func(c *testvec.Case) { c.Check(reg.StateSurvivesConfigChange(c.Arg(0), c.Arg(1))) },
		"serializeBlueprint":                func(c *testvec.Case) { c.Check(reg.SerializeBlueprint(vt.Arg(c, 0)), nil) },
		"serializeFull":                     vt.Serialize(reg.SerializeFull),
		"serializeRedacted":                 vt.Serialize(reg.SerializeRedacted),
		"calls-acquireVertexAccessToken":    tokenCalls,
		"calls-invalidateVertexAccessToken": tokenCalls,
	}
	scenario := coretest.Scenario(coretest.Options{Pipelines: vertex.Pipelines, DecodePayload: func(name string, raw *jsonx.Object) (any, error) {
		if name == string(core.Decision) {
			_, req, err := decision.ParseRequest(decision.Protocol(vt.Text(raw, "sourceProtocol")), raw.Field("raw"))
			return req, err
		}
		return raw, nil
	}})
	for op := range vertex.Pipelines {
		handlers["scenario-"+string(op)] = scenario
	}
	handlers["scenario-authenticate-request"] = func(c *testvec.Case) {
		// All Vertex exchanges run in sequence. Check their URLs by position to
		// keep coretest in strict trace mode, including intermediate state writes.
		copy := *c
		copy.Raw = jsonx.Clone(c.Raw).(*jsonx.Object)
		for _, raw := range vt.Array(copy.Raw, "turns").All() {
			turn := raw.(*jsonx.Object)
			requests := vt.Array(vt.Obj(turn, "expect"), "requests")
			for i, item := range vt.Array(turn, "exchanges").All() {
				exchange := item.(*jsonx.Object)
				if url, ok := exchange.String("url"); ok {
					if requests.At(i).(*jsonx.Object).Field("url") != url {
						c.Fatalf("exchange %d does not match its request", i)
					}
					exchange.Delete("url")
				}
			}
		}
		scenario(&copy)
	}
	testvec.RunWith(t, testvec.Options{Markers: coretest.Markers, Parallel: true}, handlers)
}

func constants(c *testvec.Case) {
	switch c.Raw.Field("name") {
	case "vertexUpstreamRegistration":
		c.Check(vt.Runtime(vertex.Registration), nil)
	case "vertexControlPlaneRegistration":
		c.Check(vt.Control(cp.Registration), nil)
	case "test public key":
		data, err := os.ReadFile("testdata/vectors/calls-acquireVertexAccessToken.json")
		if err != nil {
			c.Fatal(err)
		}
		calls, err := jsonx.Parse(string(data))
		if err != nil {
			c.Fatal(err)
		}
		for _, v := range calls.(*jsonx.Array).All() {
			row := v.(*jsonx.Object)
			if row.Field("name") != "service account assertion" {
				continue
			}
			step := vt.Array(row, "steps").At(0).(*jsonx.Object)
			creds, err := vertex.ParseCredentials(vt.Text(vt.Obj(step, "input"), "credentials"))
			if err != nil {
				c.Fatal(err)
			}
			block, _ := pem.Decode([]byte(vt.Text(creds, "privateKey")))
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				c.Fatal(err)
			}
			spki, err := x509.MarshalPKIXPublicKey(&key.(*rsa.PrivateKey).PublicKey)
			if err != nil {
				c.Fatal(err)
			}
			c.Check(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: spki})), nil)
			return
		}
		c.Fatal("missing service account assertion")
	default:
		c.Fatal("unknown constant")
	}
}
