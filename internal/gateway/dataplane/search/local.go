package search

import (
	"context"
	"errors"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/websearch"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func filtersFromSettings(settings *jsonx.Object) *jsonx.Object {
	size, _ := settings.String("search_context_size")
	filters, _ := settings.Object("filters")
	result := jsonx.NewObject(jsonx.M("maxResults", jsonx.Int(int64(websearch.MaxResultsForContextSize(size)))),
		jsonx.M("allowedDomains", filters.Field("allowed_domains")), jsonx.M("blockedDomains", filters.Field("blocked_domains")))
	switch settings.Field("external_web_access") {
	case false, "cached", "indexed":
		result.Set("indexOnly", true)
	}
	image, _ := settings.Object("image_settings")
	result.Set("maxImageResults", image.Field("max_results"))
	result.Set("imageCaption", image.Field("caption"))
	location, _ := settings.Object("user_location")
	user := jsonx.NewObject()
	for _, key := range []string{"city", "region", "country", "timezone"} {
		user.Set(key, location.Field(key))
	}
	if user.Len() > 0 {
		result.Set("userLocation", user)
	}
	return result
}

func jsonOKResponse(output string) pipeline.Record {
	head := core.ResponseHead{Status: 200, Headers: pipeline.Headers{pipeline.Plain("content-type", "application/json")}}
	body := protocol.BufferedHTTPBody{Kind: protocol.BodyJSON, Value: jsonx.NewObject(jsonx.M("encrypted_output", nil), jsonx.M("output", output))}
	return pipeline.NewRecord(core.Response.Of(core.OperationOK(head, body)))
}

var ExecuteLocalAlphaSearchStage = localStage(func(_ context.Context, s *websearch.Service, o websearch.SessionOptions) *websearch.Session {
	return s.CreateSession(o)
})

func localStage(createSession func(context.Context, *websearch.Service, websearch.SessionOptions) *websearch.Session) *pipeline.Terminal {
	return pipeline.MustTerminal(pipeline.TerminalDef{
		Name:    "gateway:alpha-search:execute-local-search",
		Request: pipeline.Spec{core.Payload.Required()}, Response: common.GatewayCoreResponse,
		Execute: func(ctx context.Context, req pipeline.Record, scope *pipeline.StageScope) (pipeline.Record, error) {
			payload := core.ObjectPayload.Get(req)
			commands, _ := payload.Object("commands")
			if err := websearch.AssertLocalWebSearchSupport(commands); err != nil {
				var unsupported *websearch.UnsupportedLocalWebSearchFeatureError
				if errors.As(err, &unsupported) {
					return jsonOKResponse(err.Error()), nil
				}
				return pipeline.Record{}, err
			}
			parsed := websearch.ParseWebSearchOperations(commands)
			if len(parsed.Ops) == 0 {
				return jsonOKResponse("No web search commands were provided. Populate at least one of `search_query`, `image_query`, `open`, or `find`."), nil
			}
			services := pipeline.ServicesOf[*common.GatewayServices](scope)
			settings, _ := payload.Object("settings")
			options := websearch.SessionOptions{APIKeyID: services.Auth.APIKey.ID, Filters: filtersFromSettings(settings)}
			if length, _ := commands.String("response_length"); websearch.IsSearchResponseLength(length) {
				options.ResponseLength = length
			}
			session := createSession(ctx, services.LocalWebSearch, options)
			batch, err := websearch.StartBatchFetch(ctx, parsed, session)
			if err != nil {
				return pipeline.Record{}, err
			}
			output, err := executeOperations(ctx, parsed.Ops, session, batch)
			if err != nil {
				return pipeline.Record{}, err
			}
			return jsonOKResponse(output), nil
		},
	})
}

func executeOperations(ctx context.Context, ops []websearch.Operation, session *websearch.Session, batch *jsonx.Object) (string, error) {
	type completion struct {
		index int
		text  string
		err   error
	}
	// Each operation can finish and record usage after another one has failed.
	done := make(chan completion, len(ops))
	// Start operations in command order without waiting for their results.
	started := make(chan struct{})
	for i, op := range ops {
		go func() {
			started <- struct{}{}
			text, err := websearch.ExecuteOperationToText(ctx, op, session, batch)
			done <- completion{i, text, err}
		}()
		<-started
	}
	parts := make([]string, len(ops))
	for range ops {
		value := <-done
		if value.err != nil {
			return "", value.err
		}
		parts[value.index] = value.text
	}
	return strings.Join(parts, "\n\n"), nil
}
