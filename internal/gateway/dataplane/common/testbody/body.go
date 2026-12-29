// Package testbody decodes gateway request vectors.
package testbody

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func RequestBody(raw *jsonx.Object) common.HTTPRequestBody {
	kind, _ := raw.String("kind")
	b := common.HTTPRequestBody{Kind: common.InboundBodyKind(kind)}
	switch b.Kind {
	case common.BodyJSON:
		b.Value = raw.Field("value")
	case common.BodyMultipart:
		b.Parts = coretest.RequestBody(raw).Parts
	}
	return b
}
