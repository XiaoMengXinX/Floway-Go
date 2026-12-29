// Package codex projects the gateway catalog into the model list understood by Codex.
package codex

import (
	"context"
	_ "embed"
	"io"

	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
	"golang.org/x/text/cases"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/language"
)

type CatalogModel = *jsonx.Object
type Catalog = *jsonx.Object
type Capabilities struct {
	ClientVersion       string
	AudioInput          bool
	UltraReasoningLevel *jsonx.Object
	PersistentProfile   *jsonx.Object
}

type Resolution struct {
	ClientVersion string
	Catalog       Catalog
	Capabilities  Capabilities
}

func object(o *jsonx.Object, k string) *jsonx.Object { v, _ := o.Object(k); return v }
func array(o *jsonx.Object, k string) *jsonx.Array   { v, _ := o.Array(k); return v }
func text(o *jsonx.Object, k string) string          { v, _ := o.String(k); return v }
func lower(s string) string                          { return cases.Lower(language.Und).String(s) }

func mustObject(raw string) *jsonx.Object {
	value, err := zodx.ParseJSON(raw)
	if err != nil {
		panic(err)
	}
	return value.(*jsonx.Object)
}

//go:embed catalog/bundled.json
var bundledJSON string

var bundled = mustObject(bundledJSON)

// BundledModelBySlug contains the read-only embedded snapshot in slug order.
var BundledModelBySlug = func() *jsonx.Object {
	index, err := indexModels(bundled)
	if err != nil {
		panic(err)
	}
	return index
}()

func indexModels(c Catalog) (*jsonx.Object, error) {
	index := jsonx.NewObject()
	for _, v := range array(c, "models").All() {
		m, err := common.ReadableObject(v, "slug")
		if err != nil {
			return nil, err
		}
		slug, ok := m.String("slug")
		if !ok {
			if _, err := common.ReadableObject(m.Field("slug"), "toLowerCase"); err != nil {
				return nil, err
			}
			return nil, jsonx.TypeErrorf("m.slug.toLowerCase is not a function")
		}
		index.Set(lower(slug), m)
	}
	return index, nil
}

var versionFromUserAgent = regexp.MustCompile("(?i)^codex[^/]*/([0-9]+[.][0-9]+[.][0-9]+(?:-[0-9A-Za-z.]+)?)")

func parseCodexVersion(ua string) string {
	if match := versionFromUserAgent.FindStringSubmatch(ua); match != nil {
		return match[1]
	}
	return ""
}

func IsCodexUserAgent(ua string) bool { return parseCodexVersion(ua) != "" }

func MeetsCodexMinimum(version, minimum string) bool {
	current := strings.SplitN(strings.ReplaceAll(version, "-", "."), ".", 4)
	required := strings.SplitN(minimum, ".", 4)
	for i := range 3 {
		if i >= len(current) || i >= len(required) {
			return len(current) == len(required) && !strings.Contains(version, "-")
		}
		a, b := zodx.ToNumber(current[i]), zodx.ToNumber(required[i])
		if a != b {
			return a > b
		}
	}
	return !strings.Contains(version, "-")
}

func levelByEffort(levels *jsonx.Array, effort string) *jsonx.Object {
	for _, v := range levels.All() {
		if level, _ := v.(*jsonx.Object); level.Field("effort") == effort {
			return level
		}
	}
	return nil
}

type persistentInfo struct {
	profile *jsonx.Object
	minimum string
}

func persistentProfileFromCatalog(c Catalog) (persistentInfo, error) {
	for _, v := range array(c, "models").All() {
		m, _ := v.(CatalogModel)
		levels, ok := m.Array("supported_reasoning_levels")
		if !ok && m.Has("supported_reasoning_levels") && m.Field("supported_reasoning_levels") != nil {
			return persistentInfo{}, jsonx.TypeErrorf("model.supported_reasoning_levels?.find is not a function")
		}
		level := levelByEffort(levels, "persistent")
		if level == nil {
			continue
		}
		profile := jsonx.NewObject(jsonx.M("reasoningLevel", level))
		messages := object(m, "model_messages")
		if instructions := text(messages, "persistent_instructions"); instructions != "" {
			profile.Set("instructions", instructions)
		}
		switch budget := messages.Field("persistent_turn_budget").(type) {
		case *jsonx.Array, *jsonx.Object:
			profile.Set("turnBudget", budget)
		}
		return persistentInfo{profile, text(m, "minimal_client_version")}, nil
	}
	return persistentInfo{}, nil
}

var bundledPersistent = func() persistentInfo {
	info, err := persistentProfileFromCatalog(bundled)
	if err != nil {
		panic(err)
	}
	return info
}()
var BundledPersistentProfile = bundledPersistent.profile

func SupportsBundledPersistent(version string) bool {
	minimum := bundledPersistent.minimum
	if minimum == "" {
		minimum = "0.177.0"
	}
	return BundledPersistentProfile != nil && (version == "0.0.0" || strings.HasPrefix(version, "0.0.0-") || MeetsCodexMinimum(version, minimum))
}

func capabilitiesFromExactCatalog(c Catalog) (Capabilities, error) {
	var caps Capabilities
	models, ok := c.Array("models")
	if !ok {
		return caps, jsonx.TypeErrorf("catalog.models is not iterable")
	}
	for _, v := range models.All() {
		m, err := common.ReadableObject(v, "multi_agent_version")
		if err != nil {
			return caps, err
		}
		if m.Field("multi_agent_version") == "v2" {
			if ultra := levelByEffort(array(m, "supported_reasoning_levels"), "ultra"); ultra != nil {
				caps.UltraReasoningLevel = ultra
				break
			}
		}
	}
	profile, err := persistentProfileFromCatalog(c)
	caps.PersistentProfile = profile.profile
	return caps, err
}

func bundledFallback() *Resolution { return &Resolution{Catalog: bundled} }

func fetchCodexCatalog(ctx context.Context, version string) jsonx.Value {
	url := "https://raw.githubusercontent.com/openai/codex/rust-v" + version + "/codex-rs/models-manager/models.json"
	res, err := platform.Fetcher()(context.WithoutCancel(ctx), url, httpx.FetchInit{})
	if err != nil {
		return nil
	}
	if res.Body == nil {
		return nil
	}
	defer res.Body.Close()
	if res.Status < 200 || res.Status >= 300 {
		return nil
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil
	}
	decoded, _ := unicode.UTF8.NewDecoder().Bytes(body)
	value, err := zodx.ParseJSON(strings.TrimPrefix(string(decoded), "\ufeff"))
	if err != nil {
		return nil
	}
	return value
}

var inMemoryCache sync.Map

// ResolveCodexCatalog caches completed resolutions, including fallbacks.
// Concurrent misses fetch independently. Treat the returned snapshot as read-only.
func ResolveCodexCatalog(ctx context.Context, ua string) (*Resolution, error) {
	version := parseCodexVersion(ua)
	if version == "" {
		return bundledFallback(), nil
	}
	if cached, ok := inMemoryCache.Load(version); ok {
		return cached.(*Resolution), nil
	}
	resolution := &Resolution{ClientVersion: version, Catalog: bundled}
	caps := &resolution.Capabilities
	if value := fetchCodexCatalog(ctx, version); value != nil {
		exact, _ := value.(Catalog)
		inferred, err := capabilitiesFromExactCatalog(exact)
		if err != nil {
			return nil, err
		}
		resolution.Catalog = exact
		*caps = inferred
		caps.AudioInput = slices.ContainsFunc(array(exact, "models").Items(), func(v jsonx.Value) bool {
			m, _ := v.(CatalogModel)
			if raw, ok := m.String("input_modalities"); ok {
				return strings.Contains(raw, "audio")
			}
			return slices.Contains(array(m, "input_modalities").Items(), "audio")
		})
	}
	caps.AudioInput = caps.AudioInput || MeetsCodexMinimum(version, "0.145.0")
	inMemoryCache.Store(version, resolution)
	return resolution, nil
}
