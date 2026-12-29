package websearch

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const FixedWebSearchConfigTestQuery = "React documentation"

func ParseWebSearchConfigDefault() contracts.WebSearchConfig {
	return contracts.WebSearchConfig{Backend: contracts.WebSearchDisabled}
}

func ParseWebSearchConfigStrict(input j.Value) (contracts.WebSearchConfig, error) {
	var config contracts.WebSearchConfig
	o := object(input)
	if o == nil {
		return config, errors.New("search config must be a JSON object")
	}
	backend := o.Field("backend")
	if backend != contracts.WebSearchDisabled && !contracts.IsWebSearchBackendName(backend) {
		text := "undefined"
		if backend != j.Undefined {
			text = common.JSONText(backend)
		}
		return config, fmt.Errorf("search config backend must be one of 'disabled', 'tavily', 'microsoft-web-iq', 'jina', got %s", text)
	}
	config.Backend = backend.(string)
	for _, field := range []struct {
		name string
		dest *string
	}{
		{"tavily", &config.TavilyAPIKey}, {"microsoftWebIq", &config.MicrosoftWebIQAPIKey}, {"jina", &config.JinaAPIKey},
	} {
		provider, ok := o.Object(field.name)
		if !ok {
			return contracts.WebSearchConfig{}, fmt.Errorf("search config %s must be an object", field.name)
		}
		key, ok := provider.String("apiKey")
		if !ok {
			return contracts.WebSearchConfig{}, fmt.Errorf("search config %s.apiKey must be a string", field.name)
		}
		*field.dest = j.Trim(key)
	}
	pt, ok := o.Object("passthroughOpenAiSearch")
	if !ok {
		return contracts.WebSearchConfig{}, errors.New("search config passthroughOpenAiSearch must be an object")
	}
	enabled, hasEnabled := pt.Bool("enabled")
	id, hasID := pt.String("upstreamId")
	model, hasModel := pt.String("model")
	if !hasEnabled || !hasID || !hasModel {
		return contracts.WebSearchConfig{}, errors.New("search config passthroughOpenAiSearch must contain enabled, upstreamId, and model")
	}
	id, model = j.Trim(id), j.Trim(model)
	if enabled && (id == "" || model == "") {
		return contracts.WebSearchConfig{}, errors.New("enabled OpenAI search passthrough requires an upstream and model")
	}
	config.PassthroughOpenAISearch = contracts.PassthroughSearch{Enabled: enabled, UpstreamID: id, Model: model}
	return config, nil
}

type Store interface {
	GetConfig(context.Context) (j.Value, error)
	SaveConfig(context.Context, contracts.WebSearchConfig) error
	Record(context.Context, contracts.WebSearchUsageRecord) error
}

type RepoStore struct{ Repo *repo.Repo }

func (s RepoStore) GetConfig(ctx context.Context) (j.Value, error) {
	config, err := s.Repo.WebSearchConfig.Get(ctx)
	if err != nil {
		return nil, err
	}
	return config.Object(), nil
}

func (s RepoStore) SaveConfig(ctx context.Context, config contracts.WebSearchConfig) error {
	return s.Repo.WebSearchConfig.Save(ctx, config)
}

func (s RepoStore) Record(ctx context.Context, usage contracts.WebSearchUsageRecord) error {
	return s.Repo.WebSearchUsage.Record(ctx, usage)
}

func resolveStore(store Store) (Store, error) {
	if store != nil {
		return store, nil
	}
	r, err := repo.Get()
	return RepoStore{r}, err
}

func LoadWebSearchConfig(ctx context.Context, store Store) (contracts.WebSearchConfig, error) {
	store, err := resolveStore(store)
	if err != nil {
		return contracts.WebSearchConfig{}, err
	}
	raw, err := store.GetConfig(ctx)
	if err != nil {
		return contracts.WebSearchConfig{}, err
	}
	if raw == nil {
		return ParseWebSearchConfigDefault(), nil
	}
	return ParseWebSearchConfigStrict(raw)
}

func SaveWebSearchConfig(ctx context.Context, input j.Value, store Store) (contracts.WebSearchConfig, error) {
	store, err := resolveStore(store)
	if err != nil {
		return contracts.WebSearchConfig{}, err
	}
	config, err := ParseWebSearchConfigStrict(input)
	if err != nil {
		return contracts.WebSearchConfig{}, err
	}
	if err := store.SaveConfig(ctx, config); err != nil {
		return contracts.WebSearchConfig{}, err
	}
	return config, nil
}

type ConfiguredBackend struct {
	Type    string
	Backend contracts.WebSearchBackendName
	Impl    Backend
}

var backendFactories = map[contracts.WebSearchBackendName]struct {
	key    func(contracts.WebSearchConfig) string
	create func(string, BackendOptions) Backend
}{
	contracts.Tavily:         {func(c contracts.WebSearchConfig) string { return c.TavilyAPIKey }, NewTavily},
	contracts.MicrosoftWebIQ: {func(c contracts.WebSearchConfig) string { return c.MicrosoftWebIQAPIKey }, NewMicrosoftWebIQ},
	contracts.Jina:           {func(c contracts.WebSearchConfig) string { return c.JinaAPIKey }, NewJina},
}

func ResolveConfiguredWebSearchBackend(config contracts.WebSearchConfig, options BackendOptions) *ConfiguredBackend {
	if config.Backend == contracts.WebSearchDisabled {
		return &ConfiguredBackend{Type: "disabled"}
	}
	name := contracts.WebSearchBackendName(config.Backend)
	factory := backendFactories[name]
	key := factory.key(config)
	if key == "" {
		return &ConfiguredBackend{Type: "missing-credential", Backend: name}
	}
	return &ConfiguredBackend{Type: "enabled", Backend: name, Impl: factory.create(key, options)}
}

func contentText(content *j.Array) string {
	texts := make([]string, content.Len())
	for i, v := range content.All() {
		texts[i] = stringField(object(v), "text")
	}
	return strings.Join(texts, "\n")
}

func toPreviewText(content *j.Array) string { return j.Slice(contentText(content), 0, 280) }

func TestWebSearchConfigConnection(ctx context.Context, config contracts.WebSearchConfig, options BackendOptions) (*j.Object, error) {
	const query = FixedWebSearchConfigTestQuery
	out := j.NewObject(j.M("ok", false), j.M("backend", config.Backend), j.M("query", query))
	fail := func(code, msg string) (*j.Object, error) {
		out.Set("error", j.NewObject(j.M("code", code), j.M("message", msg)))
		return out, nil
	}
	b := ResolveConfiguredWebSearchBackend(config, options)
	switch b.Type {
	case "disabled":
		return fail("disabled", "Search backend is disabled.")
	case "missing-credential":
		return fail("missing_credential", "Missing API key for "+config.Backend+".")
	}
	result, err := b.Impl.Search(context.WithoutCancel(ctx), j.NewObject(j.M("query", query)))
	if err != nil {
		return nil, err
	}
	if result.Field("type") == "error" {
		return fail(stringField(result, "errorCode"), stringOr(result, "message", "Search test failed."))
	}
	rows, _ := result.Array("results")
	if rows.Len() == 0 {
		return fail("no_results", "Search returned no preview results.")
	}
	previews := j.NewArray()
	for _, v := range rows.Items()[:min(3, rows.Len())] {
		row := object(v)
		item := j.NewObject(j.M("title", row.Field("title")), j.M("url", row.Field("source")))
		item.Set("pageAge", row.Field("pageAge"))
		item.Set("previewText", toPreviewText(array(row.Field("content"))))
		previews.Append(item)
	}
	out.Set("ok", true)
	out.Set("results", previews)
	return out, nil
}
