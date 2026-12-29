package azure

import (
	"reflect"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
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

func checkRecord(c *testvec.Case) {
	raw := c.Arg(0).(*jsonx.Object)
	r := record(raw)
	parsed, err := AssertUpstreamRecord(r)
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

func constants(c *testvec.Case) {
	if c.Raw.Field("symbol") == "AZURE_DEFAULT_OPTIONS" {
		c.Check(DefaultOptions, nil)
		return
	}
	r := Registration
	names := jsonx.NewObject()
	for op, p := range r.Pipelines {
		names.Set(string(op), p.Name())
	}
	c.Check(testvec.AnyOrder(jsonx.NewObject(jsonx.M("kind", r.Kind), jsonx.M("catalogMode", string(r.CatalogMode)), jsonx.M("defaultOptionsIsConstant", r.DefaultOptions == DefaultOptions), jsonx.M("keys", registrationKeys(r)), jsonx.M("pipelines", names))), nil)
}

func TestVectors(t *testing.T) {
	scenario := coretest.Scenario(coretest.Options{Pipelines: Pipelines})
	handlers := testvec.Handlers{
		"constants":                 constants,
		"assertAzureUpstreamRecord": checkRecord,
		"parseAzureUpstreamConfig":  func(c *testvec.Case) { c.Check(ParseUpstreamConfig(c.Arg(0))) },
		"parseAzureConfigFromSnapshot": func(c *testvec.Case) {
			c.Check(ParseConfigFromSnapshot(shared.ToUpstreamSnapshot(record(c.Arg(0)), 1)))
		},
		"validateAzureManualModels": func(c *testvec.Case) { c.Check(ValidateManualModels(c.Arg(0))) },
		"projectAzureModels":        func(c *testvec.Case) { c.Check(ProjectModels(record(c.Arg(0)), manual(c.Arg(1)))) },
		"azureUpstreamRegistration.getModels": func(c *testvec.Case) {
			args := c.Arg(1).(*jsonx.Object)
			c.Check(Registration.GetModels(c.Context(), record(c.Arg(0)), core.ModelsRequest{ManualModels: manual(args.Field("manualModels"))}))
		},
		"trimTrailingSlash":        func(c *testvec.Case) { c.Check(TrimTrailingSlash(c.Arg(0).(string)), nil) },
		"isFoundryProjectRootPath": func(c *testvec.Case) { c.Check(IsFoundryProjectRootPath(c.Arg(0).(string)), nil) },
		"azureEndpointField":       func(c *testvec.Case) { c.Check(EndpointField(c.Arg(0), c.Arg(1).(string))) },
		"azureResourceRootUrl":     func(c *testvec.Case) { c.Check(ResourceRootURL(c.Arg(0).(string))) },
		"azureAnthropicBaseUrl":    func(c *testvec.Case) { c.Check(AnthropicBaseURL(c.Arg(0).(string))) },
		"azureOpenAiV1BaseUrl":     func(c *testvec.Case) { c.Check(OpenAIV1BaseURL(c.Arg(0).(string))) },
		"azureOpenAiV1Url": func(c *testvec.Case) {
			query, _ := c.Arg(2).(string)
			c.Check(OpenAIV1URL(c.Arg(0).(string), c.Arg(1).(string), query))
		},
		"azureDeploymentScopedOpenAIAudioTranscriptionUrl": func(c *testvec.Case) {
			c.Check(DeploymentScopedOpenAIAudioTranscriptionURL(c.Arg(0).(string), c.Arg(1).(string)))
		},
		"openAIHeaders": func(c *testvec.Case) {
			kind, ok := c.Arg(1).(string)
			if !ok {
				kind = "json"
			}
			coretest.Check(c, OpenAIHeaders(c.Arg(0).(*jsonx.Object), common.BodyKind(kind)), nil)
		},
		"anthropicHeaders": func(c *testvec.Case) { coretest.Check(c, AnthropicHeaders(c.Arg(0).(*jsonx.Object)), nil) },
	}
	for op := range Pipelines {
		handlers["scenario-"+string(op)] = scenario
	}
	handlers["scenario-decision"] = coretest.Scenario(coretest.Options{Pipelines: Pipelines, DecodePayload: func(_ string, raw *jsonx.Object) (any, error) {
		_, req, err := decision.ParseRequest(decision.Protocol(raw.Field("sourceProtocol").(string)), raw.Field("raw"))
		return req, err
	}})
	testvec.RunWith(t, testvec.Options{Markers: coretest.Markers, Parallel: true}, handlers)
}
