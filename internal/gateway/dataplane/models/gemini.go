package models

import (
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/host"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/jsvalue"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func toGeminiModel(m catalog.InternalModel) *jsonx.Object {
	id := text(m, "id")
	name, ok := m.String("display_name")
	if !ok {
		name = id
	}
	methods := jsonx.NewArray("generateContent", "streamGenerateContent")
	if shared.HasChatEndpoint(object(m, "endpoints")) {
		methods.Append("countTokens")
	}
	limits := object(m, "limits")
	input, ok := limits.Get("max_prompt_tokens")
	if !ok || input == nil {
		input = limits.Field("max_context_window_tokens")
	}
	result := jsonx.NewObject(
		jsonx.M("name", "models/"+id), jsonx.M("baseModelId", id), jsonx.M("displayName", name),
		jsonx.M("supportedGenerationMethods", methods), jsonx.M("inputTokenLimit", input),
		jsonx.M("outputTokenLimit", limits.Field("max_output_tokens")),
		jsonx.M("temperature", jsonx.Int(1)), jsonx.M("topP", jsonx.Float(0.95)), jsonx.M("topK", jsonx.Int(40)))
	if pricing := m.Field("pricing"); jsvalue.Truthy(pricing) {
		result.Set("pricing", pricing)
	}
	return result
}

func geminiError(w http.ResponseWriter, r *http.Request, status int, message string) error {
	detail := jsonx.NewObject(jsonx.M("code", jsonx.Int(int64(status))), jsonx.M("message", message))
	if code, ok := common.GoogleRPCStatusForHTTPStatus(status); ok {
		detail.Set("status", code)
	}
	return writeError(w, r, status, detail)
}

func geminiModelLoadError(w http.ResponseWriter, r *http.Request, err error) error {
	return geminiError(w, r, 502, err.Error())
}

func isGeminiListedModel(m catalog.InternalModel) bool {
	endpoints := object(m, "endpoints")
	return m.Field("kind") == "generation" && (shared.HasChatEndpoint(endpoints) || shared.HasImageEndpoint(endpoints))
}

func loadGeminiModels(entries *jsonx.Array) *jsonx.Array {
	out := jsonx.NewArray()
	for _, entry := range entries.All() {
		m := object(entry.(*jsonx.Object), "model")
		if isGeminiListedModel(m) {
			out.Append(toGeminiModel(m))
		}
	}
	return out
}

func writeGemini(w http.ResponseWriter, r *http.Request, value *jsonx.Object) error {
	response, err := gwruntime.EncodedJSONResponse(r.Header, value, gwruntime.ResponseInit{})
	if err != nil {
		return geminiModelLoadError(w, r, err)
	}
	return response.Write(w, r)
}

func ServeGeminiModels(w http.ResponseWriter, r *http.Request, reader catalog.Reader) error {
	return ServeGeminiModelsWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil })
}

func ServeGeminiModelsWithProvider(w http.ResponseWriter, r *http.Request, loadReader ReaderProvider) error {
	entries, _, err := loadModels(r, loadReader, nil, host.CatalogGemini)
	if err != nil {
		return geminiModelLoadError(w, r, err)
	}
	return writeGemini(w, r, jsonx.NewObject(jsonx.M("models", loadGeminiModels(entries))))
}

func ServeGeminiModelInfo(w http.ResponseWriter, r *http.Request, reader catalog.Reader) error {
	return ServeGeminiModelInfoWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil })
}

func ServeGeminiModelInfoWithProvider(w http.ResponseWriter, r *http.Request, loadReader ReaderProvider, registry ...*Registry) error {
	_, raw, _ := strings.Cut(r.URL.Path, "/models/")
	id := strings.TrimPrefix(raw, "models/")
	if id == "" {
		return geminiError(w, r, 404, "Model not found: ")
	}
	var transforms []Hook
	for _, h := range registeredHooks(registry) {
		if h.Transform != nil {
			transforms = append(transforms, h)
		}
	}
	entries, _, err := loadModels(r, loadReader, transforms, host.CatalogGemini)
	if err != nil {
		return geminiModelLoadError(w, r, err)
	}
	for _, v := range entries.All() {
		m := object(v.(*jsonx.Object), "model")
		if m.Field("id") == id && isGeminiListedModel(m) {
			return writeGemini(w, r, toGeminiModel(m))
		}
	}
	return geminiError(w, r, 404, "Model not found: "+id)
}
