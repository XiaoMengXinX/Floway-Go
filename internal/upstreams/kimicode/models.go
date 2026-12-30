package kimicode

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode/shared"
)

func reasoning(row *j.Object) (*j.Object, error) {
	if row.Field("supports_reasoning") != true || !row.Has("think_efforts") {
		return nil, nil
	}
	config, err := shared.Object(row.Field("think_efforts"), "Kimi Code think_efforts")
	if err != nil {
		return nil, err
	}
	if config.Field("support") != true {
		return nil, nil
	}
	all, ok := config.Array("valid_efforts")
	if !ok {
		return nil, j.TypeErrorf("Kimi Code valid_efforts must be an array")
	}
	supported := j.NewArray()
	none, found := false, false
	for _, item := range all.All() {
		name, err := shared.String(item, "Kimi Code effort", false)
		if err != nil {
			return nil, err
		}
		if name == config.Field("default_effort") {
			found = true
		}
		if name == "none" {
			none = true
		} else {
			supported.Append(name)
		}
	}
	def, err := shared.String(config.Field("default_effort"), "Kimi Code default_effort", false)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, j.TypeErrorf("Kimi Code default_effort must belong to valid_efforts")
	}
	if supported.Len() == 0 {
		return nil, nil
	}
	if def == "none" {
		def = supported.At(0).(string)
	}
	result := j.NewObject(j.M("effort", j.NewObject(j.M("supported", supported), j.M("default", def))))
	if none || row.Field("supports_thinking_type") != "only" {
		result.Set("can_disable", true)
	}
	return result, nil
}

type catalogRow struct {
	id, wire, display string
	fast, image       bool
	context           j.Number
	created           any
	reasoning         *j.Object
}

func parseRow(raw any, warn func(...any)) (*catalogRow, error) {
	row, err := shared.Object(raw, "Kimi Code model")
	if err != nil {
		return nil, err
	}
	id, err := shared.String(row.Field("id"), "Kimi Code model.id", false)
	if err != nil {
		return nil, err
	}
	display, err := shared.String(row.Field("display_name"), "Kimi Code model.display_name", false)
	if err != nil {
		return nil, err
	}
	public := PublicModelID(id, display)
	if public == "" {
		warn("Skipping Kimi Code model with an unrecognized display name:", id, display)
		return nil, nil
	}
	if strings.HasSuffix(public, "-256k") {
		return nil, nil
	}
	r, err := reasoning(row)
	if err != nil {
		return nil, err
	}
	created := row.Field("created")
	if created != j.Undefined {
		if _, err = shared.Number(created, "Kimi Code model.created"); err != nil {
			return nil, err
		}
	}
	length, err := shared.Number(row.Field("context_length"), "Kimi Code model.context_length")
	if err != nil {
		return nil, err
	}
	return &catalogRow{id: public, wire: id, display: display, fast: strings.HasSuffix(id, "-highspeed"), image: row.Field("supports_image_in") == true, context: length, created: created, reasoning: r}, nil
}

func (row *catalogRow) model(opts s.Options, fast *catalogRow) (s.Model, error) {
	label, err := ModelLabel(row.display)
	if err != nil {
		return nil, err
	}
	m := j.NewObject(j.M("id", row.id), j.M("upstreamModelId", row.wire), j.M("display_name", label))
	if row.created != j.Undefined {
		m.Set("created", row.created)
	}
	data := j.NewObject()
	length, image := row.context, row.image
	if row.fast {
		data.Set("fastModelId", row.wire)
	} else {
		data.Set("standardModelId", row.wire)
	}
	if fast != nil {
		data.Set("fastModelId", fast.wire)
		length = j.Float(min(length.Float64(), fast.context.Float64()))
		image = image && fast.image
	}
	input := j.NewArray("text")
	if image {
		input.Append("image")
	}
	generation := j.NewObject(j.M("modalities", j.NewObject(j.M("input", input), j.M("output", j.NewArray("text")))))
	if row.reasoning != nil {
		generation.Set("reasoning", row.reasoning)
	}
	m.Set("owned_by", "kimi")
	m.Set("limits", j.NewObject(j.M("max_context_window_tokens", length)))
	m.Set("kind", "generation")
	m.Set("endpoints", j.NewObject(j.M("openaiChatCompletions", j.NewObject()), j.M("openaiResponses", j.NewObject()), j.M("anthropicMessages", j.NewObject())))
	m.Set("upstreamData", data)
	m.Set("options", opts)
	m.Set("generation", generation)
	m.Set("opaqueBlobCompatibilityScope", j.NewObject(j.M("bindToUpstream", true)))
	if price := PricingForPublicModelID(row.id); price != nil {
		m.Set("pricing", price)
	}
	return m, nil
}

func projectCatalog(v any, opts s.Options, warn func(...any)) ([]s.Model, error) {
	body, err := shared.Object(v, "Kimi Code models")
	if err != nil {
		return nil, err
	}
	data, ok := body.Array("data")
	if !ok {
		return nil, j.TypeErrorf("Kimi Code models.data must be an array")
	}
	var rows []*catalogRow
	standard := map[string]*catalogRow{}
	for _, raw := range data.All() {
		row, err := parseRow(raw, warn)
		if err != nil {
			return nil, err
		}
		if row == nil {
			continue
		}
		rows = append(rows, row)
		if !row.fast {
			standard[row.id] = row
		}
	}
	merged := map[string]bool{}
	fastByStandardID := map[string]*catalogRow{}
	for _, row := range rows {
		base := standard[row.id]
		if !row.fast || base == nil {
			continue
		}
		a, b := ParseModelName(base.display), ParseModelName(row.display)
		if a != nil && b != nil && *a == *b {
			fastByStandardID[base.wire] = row
		}
	}
	for _, row := range fastByStandardID {
		merged[row.wire] = true
	}
	published := rows[:0]
	seen := map[string]bool{}
	for _, row := range rows {
		if merged[row.wire] {
			continue
		}
		if seen[row.id] {
			return nil, j.TypeErrorf("Kimi Code catalog contains conflicting model families: %s", row.id)
		}
		seen[row.id] = true
		published = append(published, row)
	}
	if len(published) == 0 {
		return nil, j.TypeErrorf("Kimi Code catalog contains no publishable models")
	}
	models := make([]s.Model, 0, len(published))
	for _, row := range published {
		m, err := row.model(opts, fastByStandardID[row.wire])
		if err != nil {
			return nil, err
		}
		models = append(models, m)
	}
	return models, nil
}

func FetchModels(ctx context.Context, c *j.Object, f httpx.Fetcher, opts s.Options) ([]s.Model, error) {
	return fetchModels(ctx, c, f, opts, catalogWarning)
}

func catalogWarning(args ...any) { fmt.Fprintln(os.Stderr, args...) }

func fetchModels(ctx context.Context, c *j.Object, f httpx.Fetcher, opts s.Options, warn func(...any)) ([]s.Model, error) {
	return core.FetchUpstreamModels(func() (*httpx.Response, error) {
		return Fetch(ctx, c, "/models", httpx.FetchInit{Method: "GET"}, f)
	}, func(value any) ([]s.Model, bool, error) {
		models, err := projectCatalog(value, opts, warn)
		if err != nil {
			return nil, false, core.NewModelsUnavailableError(nil, err)
		}
		return models, true, nil
	})
}

func GetModels(ctx context.Context, record *s.UpstreamRecord, req core.ModelsRequest) ([]s.Model, error) {
	return getModels(ctx, record, req, catalogWarning)
}

func getModels(ctx context.Context, record *s.UpstreamRecord, req core.ModelsRequest, warn func(...any)) ([]s.Model, error) {
	u, err := AssertRecord(record)
	if err != nil {
		return nil, err
	}
	return fetchModels(ctx, u.Config.(*j.Object), req.Fetcher, s.ResolveEffectiveOptions(DefaultOptions, u.OptionOverrides), warn)
}
