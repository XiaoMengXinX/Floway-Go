package decision

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/decision"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestSecretContentType(t *testing.T) {
	headers := pipeline.Headers{pipeline.Hidden("content-type", pipeline.NewSecret("application/json"))}
	req := pipeline.NewRecord(common.InboundHTTPBody.Of(common.HTTPRequestBody{Kind: common.BodyJSON}), core.InboundHTTPHeaders.Of(headers))
	for _, source := range []wire.Protocol{wire.OpenAIDecisions, wire.GeminiDecisions} {
		_, _, err := parseRequest(source, req)
		if err == nil || err.Error() != "Header \"content-type\" holds a Secret value and cannot be read as plain text" {
			t.Fatalf("%s: %v", source, err)
		}
	}
}
