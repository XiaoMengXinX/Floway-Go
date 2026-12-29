package kimicode

import (
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	c "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var TestGetModels = getModels
var TestSteps = map[string]p.StepDef{
	"kimiCodeArmProbesStage":                      armProbesDef,
	"kimiCodeSelectAnthropicModelStage":           selectModelDef(true),
	"kimiCodeSelectOpenAIModelStage":              selectModelDef(false),
	"kimiCodeMapAnthropicMessagesStreamStage":     mapStreamDef(c.AnthropicMessages),
	"kimiCodeMapOpenAIChatCompletionsStreamStage": mapStreamDef(c.OpenAIChatCompletions),
	"kimiCodeMapOpenAIResponsesStreamStage":       mapStreamDef(c.OpenAIResponses),
	"kimiCodeRejectOpenAIResponsesCompactStage":   rejectCompactDef,
}
