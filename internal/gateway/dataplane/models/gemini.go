package models

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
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
	return jsonx.NewObject(
		jsonx.M("name", "models/"+id), jsonx.M("baseModelId", id), jsonx.M("displayName", name),
		jsonx.M("supportedGenerationMethods", methods), jsonx.M("inputTokenLimit", input),
		jsonx.M("outputTokenLimit", limits.Field("max_output_tokens")),
		jsonx.M("temperature", jsonx.Int(1)), jsonx.M("topP", jsonx.Float(0.95)), jsonx.M("topK", jsonx.Int(40)),
		jsonx.M("pricing", m.Field("pricing")))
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

func loadGeminiModels(ctx context.Context, loadReader ReaderProvider) (*jsonx.Array, error) {
	subject, ids, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	reader, err := loadReader()
	if err != nil {
		return nil, err
	}
	listing, err := reader.LoadModelListingCatalog(ctx, subject, ids)
	if err != nil {
		return nil, err
	}
	input := listing.AliasInput(true)
	input.RealModels = slices.DeleteFunc(slices.Clone(input.RealModels), func(m catalog.InternalModel) bool { return !isGeminiListedModel(m) })
	for _, index := range []map[string]catalog.InternalModel{input.GatewayAddressableModelIDs, input.CallerAddressableModelIDs} {
		maps.DeleteFunc(index, func(_ string, m catalog.InternalModel) bool { return !isGeminiListedModel(m) })
	}
	input.Aliases = slices.DeleteFunc(slices.Clone(input.Aliases), func(a *contracts.ModelAlias) bool { return a.Kind != shared.Generation })
	out := jsonx.NewArray()
	for _, m := range catalog.MergeAliasesIntoModels(input) {
		out.Append(toGeminiModel(m))
	}
	return out, nil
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
	models, err := loadGeminiModels(r.Context(), loadReader)
	if err != nil {
		return geminiModelLoadError(w, r, err)
	}
	return writeGemini(w, r, jsonx.NewObject(jsonx.M("models", models)))
}

func ServeGeminiModelInfo(w http.ResponseWriter, r *http.Request, reader catalog.Reader) error {
	return ServeGeminiModelInfoWithProvider(w, r, func() (catalog.Reader, error) { return reader, nil })
}

func ServeGeminiModelInfoWithProvider(w http.ResponseWriter, r *http.Request, loadReader ReaderProvider) error {
	_, raw, _ := strings.Cut(r.URL.Path, "/models/")
	if raw == "" {
		return geminiError(w, r, 404, "Model not found: ")
	}
	id := strings.TrimPrefix(raw, "models/")
	models, err := loadGeminiModels(r.Context(), loadReader)
	if err != nil {
		return geminiModelLoadError(w, r, err)
	}
	for _, v := range models.All() {
		m := v.(*jsonx.Object)
		if m.Field("baseModelId") == id || m.Field("name") == "models/"+id {
			return writeGemini(w, r, m)
		}
	}
	return geminiError(w, r, 404, "Model not found: "+id)
}
