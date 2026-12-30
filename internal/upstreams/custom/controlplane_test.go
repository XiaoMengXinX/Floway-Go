package custom_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/controlplane"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx/zodtest"
)

func checkSerializer(fn cp.RecordSerializer) func(*testvec.Case) {
	return func(c *testvec.Case) {
		base, err := jsonx.Parse(`{"id":"up_custom","name":"C","enabled":true,"usage_refresh_interval_minutes":0,"sort_order":0,"created_at":"a","updated_at":"b","option_overrides":{},"option_defaults":null,"disabled_public_model_ids":[],"proxy_fallback_list":[],"model_prefix":null,"hue":210}`)
		if err != nil {
			c.Fatal(err)
		}
		model, err := jsonx.Parse(`{"upstreamModelId":"m","kind":"generation","endpoints":{"openaiChatCompletions":{}}}`)
		if err != nil {
			c.Fatal(err)
		}
		c.Check(fn(base.(*jsonx.Object), record(c.Arg(0)), []jsonx.Value{model}))
	}
}

func addControlPlane(h testvec.Handlers) {
	r := controlplane.Registration
	h["customConfigSchema"] = zodtest.SafeParse(controlplane.ConfigSchema)
	h["customManualModelsSchema"] = zodtest.SafeParse(controlplane.ManualModelsSchema)
	h["customControlPlaneRegistration"] = func(c *testvec.Case) {
		c.Check(jsonx.NewObject(jsonx.M("keys", registrationKeys(r)), jsonx.M("kind", r.Kind)), nil)
	}
	h["customControlPlaneRegistration.normalizeConfig"] = func(c *testvec.Case) { c.Check(r.NormalizeConfig(record(c.Arg(0)))) }
	h["customControlPlaneRegistration.mergeConfigPatch"] = func(c *testvec.Case) {
		merged, err := r.MergeConfigPatch(record(c.Arg(0)).Config, c.JSArg(1))
		if err != nil {
			c.Fatal(err)
		}
		o := merged.(*jsonx.Object)
		for key, v := range o.All() {
			if v == jsonx.Undefined {
				o.Set(key, jsonx.NewObject(jsonx.M("$undefined", true)))
			}
		}
		if diff := testvec.Diff(c.Raw.Field("result"), o); diff != "" {
			c.Error(diff)
		}
	}
	h["customControlPlaneRegistration.validateManualModels"] = func(c *testvec.Case) { c.Check(r.ValidateManualModels(c.Arg(0))) }
	h["customControlPlaneRegistration.serializeFull"] = checkSerializer(r.SerializeFull)
	h["customControlPlaneRegistration.serializeRedacted"] = checkSerializer(r.SerializeRedacted)
	h["customControlPlaneRegistration.serializeBlueprint"] = func(c *testvec.Case) { c.Check(r.SerializeBlueprint(c.Arg(0).(*jsonx.Object)), nil) }
	h["customControlPlaneRegistration.validateCreateUpstreamBody"] = func(c *testvec.Case) {
		registry, err := cp.NewRegistry(r)
		if err != nil {
			c.Fatal(err)
		}
		body, err := cp.ValidateCreateUpstreamBody(c.Context(), registry, c.JSArg(0))
		out := jsonx.NewObject(jsonx.M("ok", err == nil))
		if err != nil {
			out.Set("error", err.Error())
		} else {
			out.Set("data", body)
		}
		c.Check(out, nil)
	}
}

func TestManualModelValues(t *testing.T) {
	raw, err := jsonx.Parse(`{"id":"u","kind":"custom","optionOverrides":{},"config":{"baseUrl":"https://custom.example.com","apiKey":"key","endpoints":{"openaiChatCompletions":{}},"ingressHeadersRules":[]}}`)
	if err != nil {
		t.Fatal(err)
	}
	manual := jsonx.NewArray(jsonx.NewArray(), jsonx.NewObject(jsonx.M("upstreamModelId", "m")))
	for _, serialize := range []cp.RecordSerializer{controlplane.Registration.SerializeFull, controlplane.Registration.SerializeRedacted} {
		value, err := serialize(jsonx.NewObject(), record(raw), manual.Items())
		if err != nil {
			t.Fatal(err)
		}
		out := value.(*jsonx.Object)
		if !jsonx.Equal(out.Field("manual_models"), manual) {
			t.Fatalf("got %#v", out.Field("manual_models"))
		}
	}
}
