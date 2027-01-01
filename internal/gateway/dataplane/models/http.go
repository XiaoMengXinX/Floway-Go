// Package models serves authenticated model listings in client-specific formats.
package models

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	setup "github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/codex"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func isClaudeCodeUserAgent(ua string) bool { return strings.HasPrefix(ua, "claude-code/") }
func isTypeSafeUserAgent(ua string) bool   { return strings.HasPrefix(ua, "typesafe-sdk/") }

var geminiClientPattern = regexp.MustCompile(`^(?:google-genai-sdk|genai-js|genai-py)/`)

func IsGeminiClient(headers http.Header) bool {
	for _, key := range []string{"User-Agent", "X-Goog-Api-Client"} {
		for _, token := range strings.FieldsFunc(strings.Join(headers.Values(key), ", "), jsonx.IsSpace) {
			if geminiClientPattern.MatchString(token) {
				return true
			}
		}
	}
	return false
}

func toClaudeCodeCatalog(list *jsonx.Object) *jsonx.Object {
	data := jsonx.NewArray()
	var first, last jsonx.Value
	for i, v := range array(list, "data").All() {
		m := v.(*jsonx.Object)
		id := text(m, "id")
		limits := object(m, "limits")
		if number(limits, "max_context_window_tokens", 0) >= 1000000 {
			id += "[1m]"
		}
		if i == 0 {
			first = id
		}
		last = id
		created := m.Field("created_at")
		if created == jsonx.Undefined {
			created = "1970-01-01T00:00:00Z"
		}
		input, _ := limits.Get("max_context_window_tokens")
		output, _ := limits.Get("max_output_tokens")
		data.Append(jsonx.NewObject(
			jsonx.M("id", id), jsonx.M("type", "model"), jsonx.M("display_name", m.Field("display_name")),
			jsonx.M("created_at", created), jsonx.M("max_input_tokens", input), jsonx.M("max_tokens", output), jsonx.M("capabilities", nil)))
	}
	return jsonx.NewObject(jsonx.M("data", data), jsonx.M("first_id", first), jsonx.M("has_more", false), jsonx.M("last_id", last))
}

func toTypeSafeCatalog(list *jsonx.Object) *jsonx.Object {
	models := jsonx.NewArray()
	for _, v := range array(list, "data").All() {
		m := v.(*jsonx.Object)
		date := "1970-01-01"
		if created, ok := m.String("created_at"); ok {
			date = jsonx.Slice(created, 0, 10)
		}
		models.Append(jsonx.NewObject(jsonx.M("name", m.Field("id")), jsonx.M("description", m.Field("display_name")), jsonx.M("release_date", date)))
	}
	return jsonx.NewObject(jsonx.M("models", models))
}

func caller(ctx context.Context) (catalog.Subject, []string, error) {
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return catalog.Subject{}, nil, err
	}
	return catalog.Subject{ID: user.ID, IsAdmin: user.IsAdmin}, gwruntime.EffectiveUpstreamIDsFromContext(ctx), nil
}

var modelsSuffix = regexp.MustCompile(`/(?:v1/)?models$`)

func gatewayURL(r *http.Request) (string, error) {
	u := *r.URL
	if u.Scheme == "" {
		u.Scheme = "http"
		if r.TLS != nil {
			u.Scheme = "https"
		}
	}
	if u.Host == "" {
		u.Host = r.Host
	}
	parsed, err := weburl.Parse(u.String())
	if err != nil {
		return "", err
	}
	return parsed.Origin() + modelsSuffix.ReplaceAllString(parsed.Pathname(), ""), nil
}

// ReaderProvider resolves the catalog reader when a handler needs model data.
type ReaderProvider func() (catalog.Reader, error)

func loadModels(r *http.Request, loadReader ReaderProvider, hooks []Hook, output host.CatalogOutput) (*jsonx.Array, http.Handler, error) {
	load := func() (*jsonx.Array, error) {
		reader, err := loadReader()
		if err != nil {
			return nil, err
		}
		subject, ids, err := caller(r.Context())
		if err != nil {
			return nil, err
		}
		listing, err := reader.LoadModelListingCatalog(r.Context(), subject, ids)
		if err != nil {
			return nil, err
		}
		return catalogEntries(listing)
	}
	if len(hooks) > 0 {
		entries, response, err := host.RunModelsCatalog(r, hooks, output, load)
		if err != nil || entries != nil || response != nil {
			return entries, response, err
		}
	}
	entries, err := load()
	return entries, nil, err
}

func formatModels(r *http.Request, list *jsonx.Object, ua, endpoint, provider string) (*jsonx.Object, error) {
	var err error
	switch {
	case IsPiUserAgent(ua), IsOmpUserAgent(ua):
		if endpoint == "" {
			endpoint, err = gatewayURL(r)
			if err != nil {
				return nil, err
			}
		}
		if IsPiUserAgent(ua) {
			return ToPiCatalog(array(list, "data"), endpoint+"/v1", provider)
		}
		return ToOmpCatalog(list, endpoint, provider)
	case isTypeSafeUserAgent(ua):
		return toTypeSafeCatalog(list), nil
	case isClaudeCodeUserAgent(ua):
		return toClaudeCodeCatalog(list), nil
	default:
		return list, nil
	}
}

func queryValue(query *jsonx.Object, key string) string {
	if values, ok := query.Array(key); ok {
		return values.At(0).(string)
	}
	return text(query, key)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, detail *jsonx.Object) error {
	return gwruntime.WriteJSON(w, r, status, jsonx.NewObject(jsonx.M("error", detail)))
}

// ServeModels reads the user and effective upstream filter from gateway auth.
func ServeModels(w http.ResponseWriter, r *http.Request, reader catalog.Reader) error {
	return ServeModelsWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil })
}

// ServeModelsWithProvider resolves the catalog reader only when model data is needed.
func ServeModelsWithProvider(w http.ResponseWriter, r *http.Request, loadReader ReaderProvider, registry ...*Registry) error {
	ua := r.UserAgent()
	gemini := IsGeminiClient(r.Header)
	configurable := IsPiUserAgent(ua) || IsOmpUserAgent(ua)
	output := host.CatalogJSON
	switch {
	case gemini:
		output = host.CatalogGemini
	case codex.IsCodexUserAgent(ua):
		output = host.CatalogCodex
	case configurable:
		output = host.CatalogAgent
	case isTypeSafeUserAgent(ua):
		output = host.CatalogTypeSafe
	case isClaudeCodeUserAgent(ua):
		output = host.CatalogClaude
	}
	entries, custom, err := loadModels(r, loadReader, registeredHooks(registry), output)
	if custom != nil {
		custom.ServeHTTP(w, r)
		return nil
	}
	if gemini {
		if err != nil {
			return geminiModelLoadError(w, r, err)
		}
		return writeGemini(w, r, jsonx.NewObject(jsonx.M("models", loadGeminiModels(entries))))
	}
	var list *jsonx.Object
	if err == nil && output == host.CatalogCodex {
		list, err = codexModels(r.Context(), ua, entries)
	} else if err == nil {
		endpoint, provider := "", "floway"
		if configurable {
			query := zodx.QueryValues(r.URL.RawQuery)
			if query.Has("endpoint") {
				value, err := setup.NormalizeAgentSetupEndpoint(queryValue(query, "endpoint"))
				if err != nil {
					return writeError(w, r, 400, jsonx.NewObject(jsonx.M("message", err.Error()), jsonx.M("type", "invalid_request_error")))
				}
				endpoint = value
			}
			if query.Has("provider") {
				provider = queryValue(query, "provider")
				if _, err := zodx.Parse(r.Context(), setup.AgentSetupProviderSchema, provider); err != nil {
					return writeError(w, r, 400, jsonx.NewObject(jsonx.M("message", "Invalid provider identifier"), jsonx.M("type", "invalid_request_error")))
				}
			}
		}
		list, err = formatModels(r, publicList(entries), ua, endpoint, provider)
	}
	if err == nil {
		response, encodeErr := gwruntime.EncodedJSONResponse(r.Header, list, gwruntime.ResponseInit{})
		if encodeErr == nil {
			return response.Write(w, r)
		}
		err = encodeErr
	}
	if configurable {
		return writeError(w, r, 502, shared.ToInternalDebugError(err))
	}
	return writeError(w, r, 502, jsonx.NewObject(jsonx.M("message", err.Error()), jsonx.M("type", "api_error")))
}
