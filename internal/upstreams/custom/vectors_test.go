package custom_test

import (
	"crypto/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/rerank"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
	rules "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/shared"
)

func record(v any) *shared.UpstreamRecord {
	o := v.(*jsonx.Object)
	id, _ := o.String("id")
	kind, _ := o.String("kind")
	options, _ := o.Object("optionOverrides")
	state, _ := o.Get("state")
	return &shared.UpstreamRecord{ID: id, Kind: kind, Config: o.Field("config"), State: state, OptionOverrides: options}
}

func manual(v any) []shared.ModelConfig {
	a, _ := v.(*jsonx.Array)
	models := make([]shared.ModelConfig, 0, a.Len())
	for _, m := range a.All() {
		models = append(models, m.(*jsonx.Object))
	}
	return models
}

func checkRecord(c *testvec.Case) {
	raw := c.Arg(0).(*jsonx.Object)
	r := record(raw)
	parsed, err := custom.AssertUpstreamRecord(r)
	if err != nil {
		c.Check(nil, err)
		return
	}
	copy := *parsed
	copy.Config = r.Config
	if parsed == r || !reflect.DeepEqual(copy, *r) {
		c.Fatal("expected a shallow record copy")
	}
	out := raw.ShallowCopy()
	out.Set("config", parsed.Config)
	c.Check(out, nil)
}

func checkSnapshot(c *testvec.Case) {
	if len(c.Args()) != 0 {
		c.Check(custom.ParseConfigFromSnapshot(shared.ToUpstreamSnapshot(record(c.Arg(0)), 1)))
		return
	}
	config, err := jsonx.Parse(`{"baseUrl":"https://example.com","apiKey":"","endpoints":{},"ingressHeadersRules":[]}`)
	if err != nil {
		c.Fatal(err)
	}
	snapshot := &shared.UpstreamSnapshot{Kind: "custom", Config: config}
	other := *snapshot
	read := func(s *shared.UpstreamSnapshot) *jsonx.Object {
		parsed, err := custom.ParseConfigFromSnapshot(s)
		if err != nil {
			c.Fatal(err)
		}
		return parsed
	}
	parsed := read(snapshot)
	c.Check(jsonx.NewObject(jsonx.M("sameSnapshotSameObject", parsed == read(snapshot)), jsonx.M("otherSnapshotSameObject", parsed == read(&other))), nil)
}

func stagePorts(c *testvec.Case) {
	def := custom.TestFilterDef
	switch c.Raw.Field("symbol") {
	case "customNormalizeGeminiModelStage":
		def = custom.TestGeminiDef
	case "customAnthropicMessagesFilterInboundHeadersStage":
		def = custom.TestAnthropicFilterDef
	}
	slots := func(spec pipeline.Spec) *jsonx.Array {
		out := jsonx.NewArray()
		for _, s := range spec {
			presence := "required"
			if s.Presence == pipeline.Optional {
				presence = "optional"
			}
			out.Append(jsonx.NewArray(s.Key, presence))
		}
		return out
	}
	edge := func(e pipeline.Edge) *jsonx.Object {
		keys := jsonx.NewArray()
		for _, k := range e.Consumes {
			keys.Append(k.Name())
		}
		return jsonx.NewObject(jsonx.M("needs", slots(e.Needs)), jsonx.M("provides", slots(e.Provides)), jsonx.M("consumes", keys))
	}
	var short any
	if def.ShortCircuit != nil {
		short = slots(def.ShortCircuit)
	}
	c.Check(jsonx.NewObject(jsonx.M("kind", "step"), jsonx.M("name", def.Name), jsonx.M("request", edge(def.Request)), jsonx.M("response", edge(def.Response)), jsonx.M("shortCircuit", short)), nil)
}

func runScenario(c *testvec.Case) {
	options := coretest.Options{Pipelines: custom.Pipelines}
	if op := c.Raw.Field("pipeline"); op == "rerank" || op == "decision" {
		options.DecodePayload = func(name string, o *jsonx.Object) (any, error) {
			source, ok := o.String("sourceProtocol")
			if !ok {
				return o, nil
			}
			if name == "rerank" {
				_, req, err := rerank.ParseRequest(rerank.Protocol(source), o.Field("raw"))
				return req, err
			}
			_, req, err := decision.ParseRequest(decision.Protocol(source), o.Field("raw"))
			return req, err
		}
	}
	coretest.Scenario(options)(c)
}

// The multipart vectors use the same sixteen bytes for every boundary.
type boundaryReader struct{}

func (boundaryReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(i * 17)
	}
	return len(p), nil
}

func TestVectors(t *testing.T) {
	previous := rand.Reader
	rand.Reader = boundaryReader{}
	t.Cleanup(func() { rand.Reader = previous })
	r := custom.Registration
	handlers := testvec.Handlers{
		"CUSTOM_DEFAULT_OPTIONS":                        func(c *testvec.Case) { c.Check(rules.DefaultOptions, nil) },
		"CUSTOM_OPENAI_RESPONSES_RETENTION_MAX_SECONDS": func(c *testvec.Case) { c.Check(rules.OpenAIResponsesRetentionMaxSeconds, nil) },
		"customIngressHeaderNameIssue": func(c *testvec.Case) {
			c.Check(rules.IngressHeaderNameIssue(c.Arg(0).(string)), nil)
		},
		"isCustomIngressHeaderValue":    func(c *testvec.Case) { c.Check(rules.IsIngressHeaderValue(c.Arg(0).(string)), nil) },
		"parseCustomUpstreamConfig":     func(c *testvec.Case) { c.Check(custom.ParseUpstreamConfig(c.JSArg(0))) },
		"assertCustomUpstreamRecord":    checkRecord,
		"parseCustomConfigFromSnapshot": checkSnapshot,
		"validateCustomManualModels":    func(c *testvec.Case) { c.Check(custom.ValidateManualModels(c.Arg(0))) },
		"pathOverrideFor": func(c *testvec.Case) {
			c.Check(custom.PathOverrideFor(c.Arg(0).(*jsonx.Object), c.Arg(1).(string)), nil)
		},
		"derivedPathFor": func(c *testvec.Case) {
			c.Check(custom.DerivedPathFor(c.Arg(0).(*jsonx.Object), c.Arg(1).(string), c.Arg(2).(string)), nil)
		},
		"geminiModelIdOf": func(c *testvec.Case) { c.Check(custom.GeminiModelIDOf(c.Arg(0).(string))) },
		"geminiGenerateContentPath": func(c *testvec.Case) {
			c.Check(custom.GeminiGenerateContentPath(c.Arg(0).(*jsonx.Object), c.Arg(1).(string), c.Arg(2).(string)))
		},
		"applyCustomProtocolHeaders": func(c *testvec.Case) {
			opts, _ := c.Arg(3).(*jsonx.Object)
			kind, ok := opts.String("bodyKind")
			if !ok {
				kind = "json"
			}
			coretest.Check(c, custom.ApplyProtocolHeaders(c.Arg(0).(*jsonx.Object), c.Arg(1).(string), coretest.Headers(c.Arg(2)), common.BodyKind(kind)), nil)
		},
		"inferEndpointsFromModelId": func(c *testvec.Case) { c.Check(custom.InferEndpointsFromModelID(c.Arg(0).(string)), nil) },
		"projectCustomModels": func(c *testvec.Case) {
			resp, _ := c.Arg(2).(*jsonx.Object)
			c.Check(custom.ProjectModels(record(c.Arg(0)), manual(c.Arg(1)), resp))
		},
		"projectCustomManualModels": func(c *testvec.Case) { c.Check(r.ProjectManualModels(record(c.Arg(0)), manual(c.Arg(1)))) },
		"customUpstreamRegistration": func(c *testvec.Case) {
			ops := jsonx.NewArray()
			for _, op := range custom.TestOperations {
				if r.Pipelines[op] != nil {
					ops.Append(string(op))
				}
			}
			if ops.Len() != len(r.Pipelines) {
				c.Fatal("unexpected operation")
			}
			c.Check(jsonx.NewObject(jsonx.M("kind", r.Kind), jsonx.M("catalogMode", string(r.CatalogMode)), jsonx.M("pipelines", ops), jsonx.M("hasRunScheduledTask", r.RunScheduledTask != nil)), nil)
		},
		"customUpstreamRegistration.optionDefaultsForRecord":  func(c *testvec.Case) { c.Check(r.OptionDefaultsForRecord(record(c.Arg(0))), nil) },
		"customUpstreamRegistration.requiresNetworkForModels": func(c *testvec.Case) { c.Check(r.RequiresNetworkForModels(record(c.Arg(0))), nil) },
		"customUpstreamRegistration.sameRemoteConnection":     func(c *testvec.Case) { c.Check(r.SameRemoteConnection(record(c.Arg(0)), record(c.Arg(1)))) },
		"customUpstreamRegistration.getModels":                checkFetch,
		"fetchCustomModels":                                   checkFetch,
		"customFetchModels":                                   checkFetch,
		"stagePorts":                                          stagePorts,
		"scenario-pipelines":                                  runScenario, "scenario-anthropic": runScenario, "scenario-responses": runScenario,
	}
	addControlPlane(handlers)
	testvec.RunWith(t, testvec.Options{Markers: coretest.Markers, Parallel: true}, handlers)
}

func registrationKeys(reg any) *jsonx.Array {
	v := reflect.ValueOf(reg).Elem()
	keys := jsonx.NewArray()
	for i := 0; i < v.NumField(); i++ {
		if !v.Field(i).IsZero() {
			name := v.Type().Field(i).Name
			keys.Append(strings.ToLower(name[:1]) + name[1:])
		}
	}
	return keys
}
