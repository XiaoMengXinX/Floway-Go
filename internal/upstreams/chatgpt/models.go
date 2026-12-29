package chatgpt

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func catalogHeaders(token string, id any) []httpx.HeaderLine {
	h := []httpx.HeaderLine{{Name: "authorization", Value: "Bearer " + token}}
	if id != nil {
		h = append(h, httpx.HeaderLine{Name: "chatgpt-account-id", Value: id.(string)})
	}
	return append(h,
		httpx.HeaderLine{Name: "originator", Value: Originator},
		httpx.HeaderLine{Name: "user-agent", Value: UserAgent},
		httpx.HeaderLine{Name: "version", Value: CLIVersion},
		httpx.HeaderLine{Name: "accept", Value: "application/json"},
	)
}

func (api API) FetchCatalog(ctx context.Context) ([]*j.Object, error) {
	resp, err := api.Fetcher(ctx, BackendBase+ModelsPath+"?client_version="+CLIVersion, httpx.FetchInit{Method: "GET", Headers: catalogHeaders(api.AccessToken, api.AccountID)})
	if err != nil {
		return nil, err
	}
	data, err := readBytes(resp)
	if err != nil {
		return nil, err
	}
	raw := decodeText(data)
	if resp.Status < 200 || resp.Status >= 300 {
		return nil, core.NewModelsUnavailableError(&core.ModelsResponse{Status: resp.Status, Headers: responseHeaders(resp.Headers), Body: raw}, nil)
	}
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'models')")
	}
	object, _ := v.(*j.Object)
	models, ok := object.Array("models")
	if !ok {
		return nil, errors.New("ChatGPT /models response missing models array")
	}
	out := make([]*j.Object, models.Len())
	for i, model := range models.All() {
		out[i], err = rawModel(model)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func contextWindow(o *j.Object, id, key string) (int64, error) {
	n, ok := j.ReadSafeInteger(o.Field(key))
	if !ok || n <= 0 {
		return 0, j.TypeErrorf("ChatGPT model entry %s %s must be a positive safe integer", id, key)
	}
	return n, nil
}

func rawModel(v any) (*j.Object, error) {
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("ChatGPT model entry is not an object")
	}
	id, ok := o.String("slug")
	if !ok {
		return nil, j.TypeErrorf("ChatGPT model entry missing slug")
	}
	prefix := "ChatGPT model entry " + id + " "
	name, ok := o.String("display_name")
	if !ok {
		return nil, j.TypeErrorf("%smissing display_name", prefix)
	}
	out := j.NewObject(j.M("id", id), j.M("display_name", name))
	for _, k := range []string{"context_window", "max_context_window"} {
		if k == "max_context_window" && first(o.Field(k)) == nil {
			continue
		}
		n, err := contextWindow(o, id, k)
		if err != nil {
			return nil, err
		}
		out.Set(k, j.Int(n))
	}
	for _, key := range []string{"input_modalities", "supported_reasoning_levels"} {
		if o.Field(key) == j.Undefined {
			continue
		}
		list, ok := o.Array(key)
		if !ok {
			return nil, j.TypeErrorf("%s%s not an array", prefix, key)
		}
		seen := map[string]bool{}
		values := j.NewArray()
		for _, v := range list.All() {
			value, _ := v.(string)
			if key == "supported_reasoning_levels" {
				item, _ := v.(*j.Object)
				value = text(item, "effort")
				if value == "" {
					return nil, j.TypeErrorf("%sreasoning level entry malformed", prefix)
				}
			} else if value == "" {
				return nil, j.TypeErrorf("%sinput_modalities entry must be a non-empty string", prefix)
			}
			if !seen[value] {
				values.Append(value)
				seen[value] = true
			}
		}
		if key == "supported_reasoning_levels" {
			key = "reasoning_efforts"
		}
		out.Set(key, values)
	}
	for _, pair := range [][2]string{{"supports_image_detail_original", "image_detail_original"}, {"default_reasoning_level", "default_reasoning_effort"}, {"use_responses_lite", "use_responses_lite"}} {
		k := pair[0]
		if o.Field(k) == j.Undefined {
			continue
		}
		if k == "default_reasoning_level" {
			if text(o, k) == "" {
				return nil, j.TypeErrorf("%s%s malformed", prefix, k)
			}
		} else if _, ok := o.Bool(k); !ok {
			return nil, j.TypeErrorf("%s%s not a boolean", prefix, k)
		}
		out.Set(pair[1], o.Field(k))
	}
	return out, nil
}

func ModelUsesResponsesLite(m s.Model) (bool, error) {
	if m.Field("upstreamData") == j.Undefined {
		return false, nil
	}
	data, ok := m.Object("upstreamData")
	if !ok {
		return false, j.TypeErrorf("ChatGPT model %s upstreamData is not an object", text(m, "id"))
	}
	if data.Field("useResponsesLite") == j.Undefined {
		return false, nil
	}
	lite, ok := data.Bool("useResponsesLite")
	if !ok {
		return false, j.TypeErrorf("ChatGPT model %s upstreamData.useResponsesLite is not a boolean", text(m, "id"))
	}
	return lite, nil
}

func PlanSupportsImages(v any) bool {
	plan, _ := v.(string)
	return strings.ToLower(j.Trim(plan)) != "free"
}

func openAIModel(id, name string, limits *j.Object) *j.Object {
	return j.NewObject(j.M("id", id), j.M("upstreamModelId", id), j.M("display_name", name), j.M("owned_by", "openai"), j.M("kind", "generation"), j.M("limits", limits))
}

func modelOptions(m, options, prices *j.Object) {
	m.Set("options", options)
	m.Set("opaqueBlobCompatibilityScope", j.NewObject(j.M("bindToUpstream", true), j.M("key", "openai")))
	if prices != nil {
		m.Set("pricing", prices)
	}
}

func ImageModel(options s.Options) s.Model {
	m := openAIModel(ImageModelID, "GPT-Image-2", j.NewObject())
	modalities := j.NewObject(j.M("input", j.NewArray("text", "image")), j.M("output", j.NewArray("image")))
	m.Set("generation", j.NewObject(j.M("modalities", modalities)))
	m.Set("endpoints", j.NewObject(j.M("openaiImagesGenerations", j.NewObject()), j.M("openaiImagesEdits", j.NewObject())))
	modelOptions(m, options, ImagePricing)
	return m
}

func RawToModel(raw *j.Object, options s.Options) (s.Model, error) {
	id := text(raw, "id")
	window, err := contextWindow(raw, id, "context_window")
	if err != nil {
		return nil, err
	}
	limit := window
	if raw.Field("max_context_window") != j.Undefined {
		limit, err = contextWindow(raw, id, "max_context_window")
		if err != nil {
			return nil, err
		}
		if window > limit {
			return nil, j.RangeErrorf("ChatGPT model %s context_window exceeds max_context_window", id)
		}
	}
	m := openAIModel(id, text(raw, "display_name"), j.NewObject(j.M("max_context_window_tokens", j.Int(limit))))
	m.Set("endpoints", j.NewObject(j.M("openaiResponses", j.NewObject())))
	lite := raw.Field("use_responses_lite")
	if lite == j.Undefined {
		lite = false
	}
	if _, ok := lite.(bool); !ok {
		return nil, j.TypeErrorf("ChatGPT model entry %s use_responses_lite not a boolean", id)
	}
	data := j.NewObject(j.M("useResponsesLite", lite))
	m.Set("upstreamData", data)
	modelOptions(m, options, PricingForModelID(id))
	gen := j.NewObject()
	if values, ok := raw.Array("input_modalities"); ok {
		input := j.NewArray()
		for _, v := range values.All() {
			switch v {
			case "text", "image", "audio":
				input.Append(v)
			}
		}
		gen.Set("modalities", j.NewObject(j.M("input", input), j.M("output", j.NewArray("text"))))
	}
	gen.Set("image_detail_original", first(raw.Field("image_detail_original"), false))
	efforts, _ := raw.Array("reasoning_efforts")
	def := raw.Field("default_reasoning_effort")
	if efforts.Len() > 0 && def != j.Undefined && !slices.Contains(efforts.Items(), def) {
		return nil, fmt.Errorf("ChatGPT model %s: default_reasoning_level not in supported_reasoning_levels", id)
	}
	supported := j.NewArray()
	var ultra, persistent, none bool
	for _, v := range efforts.All() {
		switch v {
		case "ultra":
			ultra = true
		case "persistent":
			persistent = true
		case "none":
			none = true
		default:
			supported.Append(v)
		}
	}
	if supported.Len() > 0 {
		if !slices.Contains(supported.Items(), def) {
			def = "medium"
			if !slices.Contains(supported.Items(), def) {
				def = supported.At(0)
			}
		}
		reasoning := j.NewObject(j.M("effort", j.NewObject(j.M("supported", supported), j.M("default", def))))
		if none {
			reasoning.Set("can_disable", true)
		}
		gen.Set("reasoning", reasoning)
	}
	if ultra || persistent || none && supported.Len() == 0 {
		data.Set("supportsDisabledReasoning", persistent)
	}
	m.Set("generation", gen)
	return m, nil
}

func GetModels(ctx context.Context, r *s.UpstreamRecord, req core.ModelsRequest) ([]s.Model, error) {
	if err := AssertRecord(r); err != nil {
		return nil, err
	}
	if err := shared.AssertState(r.State); err != nil {
		return nil, err
	}
	identity := shared.Account(r.Config.(*j.Object))
	a := AccountRef{req.Repo, r.ID, identity.Field("chatgptAccountId")}
	access, err := a.serviceToken(ctx, req.Fetcher, true)
	if err != nil {
		return nil, err
	}
	api := API{req.Fetcher, text(access, "token"), a.AccountID}
	catalog, err := api.FetchCatalog(ctx)
	if err != nil {
		return nil, err
	}
	opts := s.ResolveEffectiveOptions(DefaultOptions, r.OptionOverrides)
	lite := s.ResolveEffectiveOptions(DefaultOptions, j.NewObject(j.M("openaiResponsesWebSearch", "shim")), r.OptionOverrides)
	out := make([]s.Model, 0, len(catalog)+1)
	for _, raw := range catalog {
		options := opts
		if raw.Field("use_responses_lite") == true {
			options = lite
		}
		m, err := RawToModel(raw, options)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if PlanSupportsImages(first(access.Field("planType"), identity.Field("planType"))) {
		out = append(out, ImageModel(opts))
	}
	return out, nil
}
