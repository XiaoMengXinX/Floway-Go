package decision

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSecretContentType(t *testing.T) {
	headers := pipeline.Headers{pipeline.Hidden("content-type", pipeline.NewSecret("application/json"))}
	req := pipeline.NewRecord(common.InboundHTTPBody.Of(protocol.HTTPRequestBody{Kind: protocol.BodyJSON}), core.InboundHTTPHeaders.Of(headers))
	for _, source := range []wire.Protocol{wire.OpenAIDecisions, wire.GeminiDecisions} {
		_, _, err := parseRequest(source, req)
		if err == nil || err.Error() != "Header \"content-type\" holds a Secret value and cannot be read as plain text" {
			t.Fatalf("%s: %v", source, err)
		}
	}
}
