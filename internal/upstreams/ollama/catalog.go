package ollama

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

type RawModel struct {
	ID            string
	ModifiedAt    *int64
	Capabilities  []string
	ContextLength *float64
}

func optionalString(v any) any {
	if text, ok := v.(string); ok && text != "" {
		return text
	}
	return nil
}

func parseTagEntry(v any) (RawModel, bool) {
	o, _ := v.(*j.Object)
	name, _ := o.String("name")
	if name == "" {
		return RawModel{}, false
	}
	tag := RawModel{ID: name}
	if raw, ok := o.String("modified_at"); ok && raw != "" {
		if t, ok := shared.ParseDate(raw); ok {
			tag.ModifiedAt = new(t.Unix())
		}
	}
	return tag, true
}

func parseTagsResponse(v any) ([]RawModel, bool, error) {
	body, _ := v.(*j.Object)
	models, ok := body.Array("models")
	if !ok {
		return nil, false, nil
	}
	tags := make([]RawModel, 0, models.Len())
	for _, v := range models.All() {
		if tag, ok := parseTagEntry(v); ok {
			tags = append(tags, tag)
		}
	}
	return tags, true, nil
}

func findArchSuffixedNumber(info *j.Object, suffix string) *float64 {
	for key, v := range info.All() {
		if strings.HasPrefix(key, "general.") || !strings.HasSuffix(key, suffix) {
			continue
		}
		if n, ok := j.ReadFinite(v); ok && n > 0 {
			return &n
		}
	}
	return nil
}

func parseShowResponse(tag RawModel, body *j.Object) RawModel {
	caps, _ := body.Array("capabilities")
	for _, value := range caps.All() {
		if name, ok := value.(string); ok && name != "" && !slices.Contains(tag.Capabilities, name) {
			tag.Capabilities = append(tag.Capabilities, name)
		}
	}
	info, _ := body.Object("model_info")
	tag.ContextLength = findArchSuffixedNumber(info, ".context_length")
	return tag
}

func fetchShowForTag(ctx context.Context, c *j.Object, tag RawModel, f httpx.Fetcher) RawModel {
	response, err := FetchShow(ctx, c, tag.ID, f)
	if err != nil {
		return RawModel{}
	}
	if response.Status < 200 || response.Status >= 300 {
		if response.Body != nil {
			response.Body.Close()
		}
		return RawModel{}
	}
	body, err := readObservation(response, "/api/show")
	if err != nil {
		return RawModel{}
	}
	return parseShowResponse(tag, body)
}

func FetchCatalog(ctx context.Context, c *j.Object, f httpx.Fetcher) ([]RawModel, error) {
	tags, err := core.FetchUpstreamModels(func() (*httpx.Response, error) { return FetchTags(ctx, c, f) }, parseTagsResponse)
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	for i, tag := range tags {
		wg.Go(func() { tags[i] = fetchShowForTag(ctx, c, tag, f) })
	}
	wg.Wait()
	return slices.DeleteFunc(tags, func(m RawModel) bool { return m.ID == "" }), nil
}
