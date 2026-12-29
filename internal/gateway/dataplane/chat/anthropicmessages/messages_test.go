package anthropicmessages

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/openairesponses"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestMessagesRoute(t *testing.T) {
	targets := map[core.ProtocolOp]*p.Pipeline{
		generate:                   Target,
		core.OpenAIResponses:       openairesponses.Target,
		core.OpenAIChatCompletions: openaichatcompletions.Target,
		core.GeminiGenerateContent: geminigeneratecontent.Target,
	}
	runScenarios(t, targets, "web-search", "specifics", "affinity", "targets", "candidates", "cancellation", "early-stream", "stream-errors", "upstream-errors")
}
