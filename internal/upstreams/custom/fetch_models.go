package custom

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func optionalString(raw *jsonx.Object, key string) string {
	v, _ := raw.String(key)
	return v
}

func parseLimits(raw *jsonx.Object) *jsonx.Object {
	limits, _ := raw.Object("limits")
	fallback, _ := raw.Object("limit")
	if _, ok := jsonx.ReadFinite(fallback.Field("context")); !ok {
		fallback = nil
	}
	out := jsonx.NewObject()
	for _, keys := range [][2]string{{"max_output_tokens", "output"}, {"max_context_window_tokens", "context"}, {"max_prompt_tokens", "input"}} {
		v := limits.Field(keys[0])
		if n, ok := jsonx.ReadFinite(v); ok {
			out.Set(keys[0], jsonx.Float(n))
		} else if n, ok := jsonx.ReadFinite(fallback.Field(keys[1])); ok {
			out.Set(keys[0], jsonx.Float(n))
		}
	}
	return out
}

func parseRawModel(raw *jsonx.Object) *jsonx.Object {
	id := optionalString(raw, "id")
	if id == "" {
		return nil
	}
	model := jsonx.NewObject(jsonx.M("id", id))
	if n, ok := jsonx.ReadFinite(raw.Field("created")); ok {
		model.Set("created", jsonx.Float(n))
	}
	for _, key := range []string{"created_at", "display_name", "name", "owned_by"} {
		if text := optionalString(raw, key); text != "" {
			model.Set(key, text)
		}
	}
	if limits := parseLimits(raw); limits.Len() > 0 {
		model.Set("limits", limits)
	}
	if pricing, err := shared.PricingField(raw.Field("pricing"), "pricing"); err == nil && pricing != nil {
		model.Set("pricing", pricing)
	}
	if kind := optionalString(raw, "kind"); slices.Contains(shared.ModelKinds, shared.ModelKind(kind)) {
		model.Set("kind", kind)
	}
	if gen, err := shared.GenerationField(raw.Field("generation"), "generation"); err == nil && gen != nil {
		model.Set("generation", gen)
	}
	if scope, err := shared.OpaqueBlobScopeField(raw.Field("opaqueBlobCompatibilityScope"), "opaqueBlobCompatibilityScope"); err == nil && scope != nil {
		model.Set("opaqueBlobCompatibilityScope", scope)
	}
	return model
}

func parseGeminiModel(raw *jsonx.Object) *jsonx.Object {
	id := strings.TrimPrefix(optionalString(raw, "name"), "models/")
	if id == "" {
		return nil
	}
	if methods, ok := raw.Array("supportedGenerationMethods"); ok && !slices.Contains(methods.Items(), jsonx.Value("generateContent")) {
		return nil
	}
	model := jsonx.NewObject(jsonx.M("id", id))
	if name := optionalString(raw, "displayName"); name != "" {
		model.Set("display_name", name)
	}
	limits := jsonx.NewObject()
	if n, ok := jsonx.ReadFinite(raw.Field("inputTokenLimit")); ok {
		limits.Set("max_prompt_tokens", jsonx.Float(n))
		limits.Set("max_context_window_tokens", jsonx.Float(n))
	}
	if n, ok := jsonx.ReadFinite(raw.Field("outputTokenLimit")); ok {
		limits.Set("max_output_tokens", jsonx.Float(n))
	}
	if limits.Len() > 0 {
		model.Set("limits", limits)
	}
	return model
}

type modelsCursor struct {
	name, value string
}

type modelsPage struct {
	data []*jsonx.Object
	next modelsCursor
}

func parseModelsPage(value jsonx.Value, style string, rawItems map[string]metadataItem) (modelsPage, bool, error) {
	raw, _ := value.(*jsonx.Object)
	var page modelsPage
	rows, gemini := raw.Array("models")
	parse := parseGeminiModel
	if !gemini {
		var ok bool
		rows, ok = raw.Array("data")
		if !ok {
			return page, false, nil
		}
		parse = parseRawModel
	}
	for _, v := range rows.All() {
		row, _ := v.(*jsonx.Object)
		if m := parse(row); m != nil {
			page.data = append(page.data, m)
			if rawItems != nil {
				id, _ := m.String("id")
				if _, exists := rawItems[id]; !exists {
					rawItems[id] = metadataItem{raw: row, parsed: m}
				}
			}
		}
	}
	if gemini {
		page.next = modelsCursor{"pageToken", optionalString(raw, "nextPageToken")}
	} else if raw.Field("has_more") == true && rows.Len() != 0 {
		id := optionalString(raw, "last_id")
		if id == "" && len(page.data) != 0 {
			id = optionalString(page.data[len(page.data)-1], "id")
		}
		name := "after"
		if raw.Field("object") != "list" && (style == "x-api-key" || raw.Has("first_id") || raw.Has("last_id")) {
			name = "after_id"
		}
		page.next = modelsCursor{name, id}
	}
	return page, true, nil
}

const maxModelsPages = 100

func FetchModels(ctx context.Context, config *jsonx.Object, fetch httpx.Fetcher) (*jsonx.Object, error) {
	return fetchModels(ctx, config, fetch, nil)
}

func fetchModels(ctx context.Context, config *jsonx.Object, fetch httpx.Fetcher, rawItems map[string]metadataItem) (*jsonx.Object, error) {
	settings, _ := config.Object("modelsFetch")
	style, _ := settings.String("authStyle")
	data := jsonx.NewArray()
	ids := make(map[string]bool)
	seen := make(map[modelsCursor]bool)
	var cursor modelsCursor
	for count := 0; count < maxModelsPages; count++ {
		page, err := core.FetchUpstreamModels(func() (*httpx.Response, error) {
			return fetchModelsPage(ctx, config, httpx.FetchInit{Method: "GET"}, fetch, cursor)
		}, func(value jsonx.Value) (modelsPage, bool, error) {
			return parseModelsPage(value, style, rawItems)
		})
		if err != nil {
			return nil, err
		}
		for _, model := range page.data {
			id, _ := model.String("id")
			if !ids[id] {
				ids[id] = true
				data.Append(model)
			}
		}
		cursor = page.next
		if cursor.value == "" {
			return jsonx.NewObject(jsonx.M("data", data)), nil
		}
		if seen[cursor] {
			return nil, core.NewModelsUnavailableError(nil, fmt.Errorf("Upstream /models pagination repeated cursor %s=%s", cursor.name, cursor.value))
		}
		seen[cursor] = true
	}
	return nil, core.NewModelsUnavailableError(nil, fmt.Errorf("Upstream /models pagination exceeded %d pages", maxModelsPages))
}
