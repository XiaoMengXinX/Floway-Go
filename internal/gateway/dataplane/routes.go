package dataplane

import (
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/catalog"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/hosts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/models"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
)

type PublicRouter interface {
	Public(method, path string, handler gwruntime.Handler)
}
type MountDataPlaneOptions = hosts.Options

var geminiGenerateContentHostError = common.RenderGeminiHostError(func(any) int { return 500 })

func routeKey(id string) string {
	switch id {
	case "geminiGenerateContentAction":
		return "geminiGenerateContent"
	case "codexAlphaSearch":
		return "alphaSearch"
	case "codexOpenAIResponses":
		return "openaiResponses"
	case "codexOpenAIResponsesCompact":
		return "openaiResponsesCompact"
	case "codexOpenAIResponsesWebSocket":
		return "openaiResponsesWebSocket"
	case "codexOpenAIImagesGenerations":
		return "openaiImagesGenerations"
	case "codexOpenAIImagesEdits":
		return "openaiImagesEdits"
	}
	return id
}

func serveModelsRoute(w http.ResponseWriter, r *http.Request, key string, options MountDataPlaneOptions) error {
	loadReader := func() (catalog.Reader, error) {
		b, err := options.Resolvers.GatewayRuntimeBindingsFromContext(r)
		if err != nil {
			return catalog.Reader{}, err
		}
		return catalog.NewReader(b.Repo), nil
	}
	if key == "geminiModel" {
		return models.ServeGeminiModelInfoWithProvider(w, r, loadReader, options.ModelsCatalog)
	}
	return models.ServeModelsWithProvider(w, r, loadReader, options.ModelsCatalog)
}

func (d *DataPlane) MountDataPlane(router PublicRouter, options MountDataPlaneOptions) error {
	if _, err := d.GetCompiledDataPlane(); err != nil {
		return err
	}
	for _, route := range contracts.PublicDataPlaneRoutes {
		key := routeKey(route.ID)
		handler := hosts.CreateDataPlaneAuthMiddleware(options.Resolvers, func(r *http.Request) common.HostErrorRenderer {
			switch key {
			case "models", "codexModels", "geminiModel", "openaiResponsesWebSocket":
				if key == "geminiModel" || key == "models" && models.IsGeminiClient(r.Header) {
					return geminiGenerateContentHostError
				}
				return common.RenderOpenAIHostError
			default:
				compiled, err := d.GetCompiledDataPlane()
				if err != nil {
					panic(err)
				}
				return compiled.HTTPRoutes[key].RenderHostError
			}
		}, func(w http.ResponseWriter, r *http.Request) error {
			switch key {
			case "models", "codexModels", "geminiModel":
				run := func() error { return serveModelsRoute(w, r, key, options) }
				if options.WithModelsCatalog != nil {
					return options.WithModelsCatalog(r, run)
				}
				return run()
			}
			if key == "openaiResponsesWebSocket" {
				compiled, err := d.GetCompiledDataPlane()
				if err != nil {
					return err
				}
				return hosts.ServePipelineWebSocket(w, r, compiled.OpenAIResponsesWebSocket, options)
			}
			return hosts.ServePipelineRoute(w, r, key, func() (common.CompiledGatewayHTTPRoute, error) {
				compiled, err := d.GetCompiledDataPlane()
				if err != nil {
					return common.CompiledGatewayHTTPRoute{}, err
				}
				return compiled.HTTPRoutes[key], nil
			}, options)
		})
		for _, path := range route.Paths {
			router.Public(route.Method, path, handler)
		}
	}
	return nil
}
