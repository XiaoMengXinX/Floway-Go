package copilot

import (
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSafeguardsMessagesOnly(t *testing.T) {
	for _, value := range []any{nil, true, j.NewArray(j.NewObject())} {
		payload := j.NewObject(j.M("messages", j.NewArray()), j.M("safeguards", value))
		for _, op := range []core.ProtocolOp{core.AnthropicMessages, core.AnthropicMessagesCountTokens} {
			req, err := buildRequest(op, core.BuildInput{Model: j.NewObject(), Payload: payload, Extra: p.NewRecord(authKey.Of(j.NewObject()))})
			if err != nil {
				t.Fatal(err)
			}
			if req.Body.Value.(*j.Object).Has("safeguards") != (op == core.AnthropicMessagesCountTokens) {
				t.Fatal(op)
			}
		}
	}
}
