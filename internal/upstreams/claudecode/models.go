package claudecode

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	modelsEndpoint    = "https://api.anthropic.com/v1/models?limit=100"
	thinkingBudgetMin = 1024
)

func FetchModelsList(ctx context.Context, token string, f httpx.Fetcher) ([]*j.Object, error) {
	var headers []httpx.HeaderLine
	for _, entry := range core.ClaudeCodeHeadersSonnetOpus {
		value := entry.Value
		if entry.Name == "anthropic-beta" {
			value = value + "," + oauthBeta
		}
		headers = append(headers, httpx.HeaderLine{Name: entry.Name, Value: value})
	}
	headers = append(headers, httpx.HeaderLine{Name: "authorization", Value: "Bearer " + token})
	r, err := f(ctx, modelsEndpoint, httpx.FetchInit{Method: "GET", Headers: headers})
	if err != nil {
		return nil, err
	}
	_, raw, err := readResponse(r)
	if err != nil {
		return nil, err
	}
	if r.Status < 200 || r.Status >= 300 {
		return nil, core.NewModelsUnavailableError(&core.ModelsResponse{Status: r.Status, Headers: responseHeaders(r.Headers), Body: raw}, nil)
	}
	v, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, j.TypeErrorf("Cannot read properties of null (reading 'data')")
	}
	root, _ := v.(*j.Object)
	data, ok := root.Array("data")
	if !ok {
		return nil, errors.New("Claude Code /v1/models response missing data array")
	}
	models := make([]*j.Object, data.Len())
	for i, value := range data.All() {
		models[i], err = assertAPIModel(value)
		if err != nil {
			return nil, err
		}
	}
	return models, nil
}

func assertAPIModel(raw any) (*j.Object, error) {
	const prefix = "Claude Code /v1/models entry "
	o, _ := raw.(*j.Object)
	if _, array := raw.(*j.Array); o == nil && !array {
		return nil, j.TypeErrorf(prefix + "is not an object")
	}
	id, ok := o.String("id")
	if !ok {
		return nil, j.TypeErrorf(prefix + "missing id")
	}
	display, ok := o.String("display_name")
	if !ok {
		return nil, j.TypeErrorf(prefix+"%s missing display_name", id)
	}
	maxTokens, ok := o.Number("max_input_tokens")
	if !ok {
		return nil, j.TypeErrorf(prefix+"%s missing max_input_tokens", id)
	}
	m := j.NewObject(j.M("id", id), j.M("display_name", display), j.M("max_input_tokens", maxTokens))
	if caps := parseCapabilities(object(o, "capabilities")); caps != nil {
		m.Set("capabilities", caps)
	}
	return m, nil
}

func parseCapabilities(raw *j.Object) *j.Object {
	out := j.NewObject()
	copyFlag := func(dst, src *j.Object, key string) {
		if b, ok := object(src, key).Bool("supported"); ok {
			dst.Set(key, j.NewObject(j.M("supported", b)))
		}
	}
	copyFlag(out, raw, "image_input")
	types := object(object(raw, "thinking"), "types")
	flags := j.NewObject()
	for _, key := range []string{"enabled", "adaptive", "disabled"} {
		copyFlag(flags, types, key)
	}
	if flags.Len() > 0 {
		out.Set("thinking", j.NewObject(j.M("types", flags)))
	}
	effort := object(raw, "effort")
	if b, ok := effort.Bool("supported"); ok {
		levels := j.NewObject(j.M("supported", b))
		for key := range effort.All() {
			if key != "__proto__" {
				copyFlag(levels, effort, key)
			}
		}
		out.Set("effort", levels)
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}

var dateSuffix = regexp.MustCompile(`-[0-9]{8}$`)

func AliasFromAPIID(id string) string { return dateSuffix.ReplaceAllString(id, "") }

func GenerationFromCapabilities(caps *j.Object) *j.Object {
	result := j.NewObject()
	if object(caps, "image_input").Field("supported") == true {
		result.Set("modalities", j.NewObject(j.M("input", j.NewArray("text", "image")), j.M("output", j.NewArray("text"))))
	}
	reasoning := j.NewObject()
	if effort := object(caps, "effort"); effort.Field("supported") == true {
		levels := j.NewArray()
		for key := range effort.All() {
			if object(effort, key).Field("supported") == true {
				levels.Append(key)
			}
		}
		if levels.Len() > 0 {
			preferred := levels.At(0)
			if slices.Contains(levels.Items(), any("medium")) {
				preferred = "medium"
			}
			reasoning.Set("effort", j.NewObject(j.M("supported", levels), j.M("default", preferred)))
		}
	}
	types := object(object(caps, "thinking"), "types")
	if object(types, "enabled").Field("supported") == true {
		reasoning.Set("budget_tokens", j.NewObject(j.M("min", j.Int(thinkingBudgetMin))))
	}
	if object(types, "adaptive").Field("supported") == true {
		reasoning.Set("adaptive", true)
	}
	if reasoning.Len() > 0 {
		if object(types, "disabled").Field("supported") == true {
			reasoning.Set("can_disable", true)
		}
		result.Set("reasoning", reasoning)
	}
	if result.Len() == 0 {
		return nil
	}
	return result
}

func BuildCatalog(models []*j.Object, options s.Options) []s.Model {
	out := make([]s.Model, len(models))
	for i, model := range models {
		id := text(model, "id")
		alias := AliasFromAPIID(id)
		m := j.NewObject(j.M("id", alias), j.M("upstreamModelId", id), j.M("display_name", model.Field("display_name")), j.M("owned_by", "anthropic"),
			j.M("kind", "generation"), j.M("endpoints", j.NewObject(j.M("anthropicMessages", j.NewObject()))), j.M("options", options),
			j.M("opaqueBlobCompatibilityScope", j.NewObject(j.M("bindToUpstream", true))),
			j.M("limits", j.NewObject(j.M("max_context_window_tokens", model.Field("max_input_tokens")))), j.M("upstreamData", j.NewObject(j.M("upstreamModelId", id))))
		if price, ok := PricingForPublicModelID(alias).(*j.Object); ok {
			m.Set("pricing", price)
		}
		if gen := GenerationFromCapabilities(object(model, "capabilities")); gen != nil {
			m.Set("generation", gen)
		}
		out[i] = m
	}
	return out
}

func GetModels(ctx context.Context, record *s.UpstreamRecord, request core.ModelsRequest) ([]s.Model, error) {
	if err := AssertUpstreamRecord(record); err != nil {
		return nil, err
	}
	if err := shared.AssertUpstreamState(record.State); err != nil {
		return nil, err
	}
	options := s.ResolveEffectiveOptions(DefaultOptions, record.OptionOverrides)
	access, err := EnsureAccessToken(ctx, TokenRequest{UpstreamID: record.ID, Repo: request.Repo, Fetcher: request.Fetcher})
	if err != nil {
		return nil, err
	}
	models, err := FetchModelsList(ctx, text(access.Entry, "token"), request.Fetcher)
	if err != nil {
		return nil, err
	}
	return BuildCatalog(models, options), nil
}
