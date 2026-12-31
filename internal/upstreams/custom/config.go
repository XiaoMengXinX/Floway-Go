package custom

import (
	"fmt"
	"slices"
	"strings"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	rules "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

func malformed(format string, args ...any) error {
	return fmt.Errorf("Malformed custom upstream config: "+format, args...)
}

func apiKeyField(value jsonx.Value) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", malformed("apiKey must be a string")
	}
	return jsonx.Trim(text), nil
}

func baseURLField(value jsonx.Value) (string, error) {
	text, _ := value.(string)
	text = jsonx.Trim(text)
	if text == "" {
		return "", malformed("baseUrl must be a non-empty string")
	}
	u, err := weburl.Parse(text)
	if err != nil || u.Protocol() != "https:" && u.Protocol() != "http:" {
		return "", malformed("baseUrl must be an http(s) URL")
	}
	return text, nil
}

var defaultPaths = map[string]string{
	"/completions":          "/v1/completions",
	"/chat/completions":     "/v1/chat/completions",
	"/responses":            "/v1/responses",
	"/messages":             "/v1/messages",
	"/v1beta/models":        "/v1beta/models",
	"/embeddings":           "/v1/embeddings",
	"/alpha/search":         "/v1/alpha/search",
	"/images/generations":   "/v1/images/generations",
	"/images/edits":         "/v1/images/edits",
	"/audio/transcriptions": "/v1/audio/transcriptions",
	"/audio/speech":         "/v1/audio/speech",
}

func pathOverridesField(value jsonx.Value) (*jsonx.Object, error) {
	paths, ok := value.(*jsonx.Object)
	if !ok {
		return nil, malformed("pathOverrides must be an object")
	}
	out := jsonx.NewObject()
	for key, value := range paths.All() {
		if _, ok := defaultPaths[key]; !ok {
			return nil, malformed("unsupported pathOverrides key %s", key)
		}
		path, err := shared.ValidateUpstreamPath(value, "pathOverrides."+key)
		if err != nil {
			return nil, malformed("%w", err)
		}
		out.Set(key, path)
	}
	return out, nil
}

func clientProfileField(value jsonx.Value) (string, bool, error) {
	if value == jsonx.Undefined || value == nil {
		return "", false, nil
	}
	if !shared.IsClientProfile(value) {
		return "", false, malformed("clientProfile must be one of %s", strings.Join(shared.ClientProfiles, ", "))
	}
	return value.(string), true, nil
}

func ingressHeadersRulesField(value jsonx.Value) (*jsonx.Array, error) {
	items, ok := value.(*jsonx.Array)
	if !ok {
		return nil, malformed("ingressHeadersRules must be an array")
	}
	pass := map[string]bool{}
	out := jsonx.NewArray()
	for i, item := range items.All() {
		r, ok := item.(*jsonx.Object)
		if !ok || slices.ContainsFunc(r.Keys(), func(k string) bool { return k != "key" && k != "value" }) {
			return nil, malformed("ingressHeadersRules[%d] must contain only key and value", i)
		}
		name, _ := r.String("key")
		key, issue := rules.ParseIngressHeaderName(name)
		switch issue {
		case "invalid":
			return nil, malformed("ingressHeadersRules[%d].key must be a valid HTTP header name", i)
		case "anthropic-messages-owned":
			return nil, malformed("ingressHeadersRules[%d].key %s is owned by the Anthropic Messages protocol", i, key)
		case "transport-owned":
			return nil, malformed("ingressHeadersRules[%d].key %s is owned by the HTTP transport", i, key)
		}
		v := r.Field("value")
		switch text := v.(type) {
		case nil:
			if pass[key] {
				return nil, malformed("ingressHeadersRules passes %s through more than once", key)
			}
			pass[key] = true
		case string:
			if !rules.IsIngressHeaderValue(text) {
				return nil, malformed("ingressHeadersRules[%d].value is not a valid HTTP header value", i)
			}
			v = strings.Trim(text, " \t")
		default:
			return nil, malformed("ingressHeadersRules[%d].value must be a string or null", i)
		}
		out.Append(jsonx.NewObject(jsonx.M("key", key), jsonx.M("value", v)))
	}
	return out, nil
}

var AuthStyles = []string{"bearer", "x-api-key", "x-goog-api-key"}

func modelsFetchField(value jsonx.Value) (*jsonx.Object, error) {
	if value == jsonx.Undefined {
		return jsonx.NewObject(jsonx.M("enabled", true), jsonx.M("authStyle", "bearer")), nil
	}
	raw, ok := value.(*jsonx.Object)
	if !ok {
		return nil, malformed("modelsFetch must be an object")
	}
	enabled, ok := raw.Bool("enabled")
	if !ok {
		return nil, malformed("modelsFetch.enabled must be a boolean")
	}
	style, _ := raw.String("authStyle")
	if !slices.Contains(AuthStyles, style) {
		return nil, malformed(`modelsFetch.authStyle must be "bearer", "x-api-key", or "x-goog-api-key"`)
	}
	out := jsonx.NewObject(jsonx.M("enabled", enabled), jsonx.M("authStyle", style))
	if v := raw.Field("endpoint"); v != jsonx.Undefined && v != nil && v != "" {
		path, err := shared.ValidateUpstreamPath(v, "modelsFetch.endpoint")
		if err != nil {
			return nil, malformed("%w", err)
		}
		out.Set("endpoint", path)
	}
	return out, nil
}

// MetadataProviderIDs selects dependencies before the full config is validated.
func MetadataProviderIDs(value any) []string {
	config, _ := value.(*jsonx.Object)
	fetch, _ := config.Object("modelsFetch")
	if fetch.Field("enabled") == false {
		return nil
	}
	providers, _ := config.Array("metadataProviders")
	var ids []string
	for _, v := range providers.All() {
		id, _ := v.(string)
		if plugins.PluginIDPattern.MatchString(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func metadataProvidersField(value jsonx.Value) (*jsonx.Array, error) {
	if value == nil || value == jsonx.Undefined {
		return nil, nil
	}
	items, ok := value.(*jsonx.Array)
	if !ok {
		return nil, malformed("metadataProviders must be an array")
	}
	seen := make(map[string]bool, items.Len())
	for i, v := range items.All() {
		id, _ := v.(string)
		if !plugins.PluginIDPattern.MatchString(id) {
			return nil, malformed("metadataProviders[%d] must be a valid plugin id", i)
		}
		if seen[id] {
			return nil, malformed("metadataProviders contains duplicate entry %s", id)
		}
		seen[id] = true
	}
	return items, nil
}

func retentionSecondsField(value jsonx.Value) (jsonx.Number, error) {
	if value == jsonx.Undefined {
		return jsonx.Int(0), nil
	}
	n, ok := jsonx.ReadSafeInteger(value)
	if !ok || jsonx.IsRawNumber(value) || n < 0 || n > rules.OpenAIResponsesRetentionMaxSeconds {
		return jsonx.Number{}, malformed("openaiResponsesRetentionSeconds must be an integer between 0 and %d", rules.OpenAIResponsesRetentionMaxSeconds)
	}
	return value.(jsonx.Number), nil
}

func ParseUpstreamConfig(value jsonx.Value) (*jsonx.Object, error) {
	raw, ok := value.(*jsonx.Object)
	if !ok {
		return nil, malformed("config must be an object")
	}
	providers, err := metadataProvidersField(raw.Field("metadataProviders"))
	if err != nil {
		return nil, err
	}
	key, err := apiKeyField(raw.Field("apiKey"))
	if err != nil {
		return nil, err
	}
	base, err := baseURLField(raw.Field("baseUrl"))
	if err != nil {
		return nil, err
	}
	endpoints, err := shared.EndpointsField(raw.Field("endpoints"), "custom upstream config: endpoints", true)
	if err != nil {
		return nil, err
	}
	config := jsonx.NewObject(jsonx.M("apiKey", key), jsonx.M("baseUrl", base), jsonx.M("endpoints", endpoints))
	if v := raw.Field("pathOverrides"); v != jsonx.Undefined {
		paths, err := pathOverridesField(v)
		if err != nil {
			return nil, err
		}
		config.Set("pathOverrides", paths)
	}
	if profile, ok, err := clientProfileField(raw.Field("clientProfile")); err != nil {
		return nil, err
	} else if ok {
		config.Set("clientProfile", profile)
	}
	headers, err := ingressHeadersRulesField(raw.Field("ingressHeadersRules"))
	if err != nil {
		return nil, err
	}
	fetch, err := modelsFetchField(raw.Field("modelsFetch"))
	if err != nil {
		return nil, err
	}
	seconds, err := retentionSecondsField(raw.Field("openaiResponsesRetentionSeconds"))
	if err != nil {
		return nil, err
	}
	ws, ok := raw.Bool("openaiResponsesWebSocket")
	if !ok && raw.Field("openaiResponsesWebSocket") != jsonx.Undefined {
		return nil, malformed("openaiResponsesWebSocket must be a boolean")
	}
	config.Set("ingressHeadersRules", headers)
	config.Set("modelsFetch", fetch)
	if providers.Len() > 0 {
		config.Set("metadataProviders", providers.ShallowCopy())
	}
	config.Set("openaiResponsesRetentionSeconds", seconds)
	config.Set("openaiResponsesWebSocket", ws)
	return config, nil
}

func AssertUpstreamRecord(record *shared.UpstreamRecord) (*shared.UpstreamRecord, error) {
	if record.Kind != "custom" {
		return nil, fmt.Errorf("Expected custom upstream record, got %s", record.Kind)
	}
	config, err := ParseUpstreamConfig(record.Config)
	if err != nil {
		return nil, err
	}
	r := *record
	r.Config = config
	return &r, nil
}

var ParseConfigFromSnapshot = shared.NewSnapshotConfigReader("custom", ParseUpstreamConfig)

func ValidateManualModels(raw jsonx.Value) ([]shared.ModelConfig, error) {
	if raw == nil || raw == jsonx.Undefined {
		return []shared.ModelConfig{}, nil
	}
	return shared.ModelsField(raw, "custom")
}
