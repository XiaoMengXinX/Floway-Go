package core_test

import (
	"maps"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func TestVectors(t *testing.T) {
	core.UseVectorBoundary(t)
	orig, err := core.Registry.ReplaceAllBuiltinsForTesting(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := core.Registry.ReplaceAllBuiltinsForTesting(orig); err != nil {
			t.Error(err)
		}
	})
	scenario := coretest.Scenario(coretest.Options{Build: scenarioPipeline, DecodePayload: func(_ string, raw *jsonx.Object) (any, error) { return raw, nil }})
	markers := maps.Clone(coretest.Markers)
	markers["$regexp"] = regexpMarker
	handlers := testvec.Handlers{
		"OAuthRefreshTimeoutError":                        serviceVector,
		"OAuthTokenRateLimitError":                        serviceVector,
		"UpstreamContractError":                           serviceVector,
		"UpstreamModelsUnavailableError":                  serviceVector,
		"WebSocketMessageTooLargeError":                   serviceVector,
		"WebSocketStaleConnectionError":                   serviceVector,
		"abortedError":                                    valueVector,
		"abortedHttpTransportFailure":                     valueVector,
		"advanceUpstreamResponsesPrefixHashMany":          prefixVector,
		"appendOpaqueTrailer":                             valueVector,
		"attachAnthropicBetaHeaderStage":                  requestStage,
		"beginCapturedRequestBody":                        captureVector,
		"classifyOpenAIResponsesPreviousResponseMismatch": valueVector,
		"computeOpenAIResponsesRequestPropsHash":          valueVector,
		"computeOpenAIResponsesRequestPropsHashLazy":      valueVector,
		"computeUpstreamResponsesExpiresAt":               valueVector,
		"computeUpstreamResponsesPrefixSeed":              valueVector,
		"concatBytes":                                     valueVector,
		"constants":                                       valueVector,
		"createBuildHttpRequestStage":                     requestStage,
		"createFilterInboundHeadersStage":                 requestStage,
		"createGracefulInterruptController":               valueVector,
		"createOAuthFlightRegistry":                       flightVector,
		"createUpstreamRuntimeRepo":                       serviceVector,
		"decodeJsonObjectFromBufferedBody":                valueVector,
		"decodeOpaqueValue":                               valueVector,
		"decodeProtocolErrorBody":                         valueVector,
		"encodeMultipartBody":                             multipartVector,
		"encodeOpaqueValue":                               valueVector,
		"extractOpenAIResponsesErrorCode":                 valueVector,
		"extractUpstreamResponseId":                       valueVector,
		"fetchUpstreamModels":                             serviceVector,
		"findLastCompactionIndex":                         prefixVector,
		"formatBufferedBodySnippet":                       valueVector,
		"handshakeHeadersForFirstTurn":                    valueVector,
		"isClaudeCodeShapedRequest":                       valueVector,
		"isUnauthorizedOperationResponse":                 valueVector,
		"operationErrorFromTransportFailure":              valueVector,
		"operationOk":                                     valueVector,
		"outputItemsToReplayableInputItems":               valueVector,
		"parseBufferedHttpBody":                           valueVector,
		"parseJsonObjectFrame":                            valueVector,
		"parseMetadataUserID":                             valueVector,
		"parsePreStreamErrorHead":                         valueVector,
		"protocolError":                                   valueVector,
		"rawError":                                        valueVector,
		"recordUpstreamMetrics":                           serviceVector,
		"resolveOAuthAccessToken":                         tokenVector,
		"runScheduledUsageRefresh":                        serviceVector,
		"scanOpenAIResponsesPrefixCandidates":             prefixVector,
		"scanOpenAIResponsesPrefixCandidatesLazy":         prefixVector,
		"scenario-decodeOpenAIResponsesStage":             scenario,
		"scenario-decodeProtocolResponseStage":            scenario,
		"scenario-manageOpenAIResponsesSession":           scenario,
		"scenario-readHttpResponseStage":                  scenario,
		"scenario-sendHttpStage":                          scenario,
		"scenario-sendOpenAIResponsesWebSocketStage":      scenario,
		"serializeHttpRequestBody":                        serializeVector,
		"splitOpaqueTrailer":                              valueVector,
		"stagePorts":                                      stagePorts,
		"toWebSocketUrl":                                  valueVector,
		"transportError":                                  valueVector,
		"uint16be":                                        valueVector,
		"upstreamRegistry":                                serviceVector,
		"upstreamRequiresNetworkForModels":                serviceVector,
	}
	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, handlers)
}
