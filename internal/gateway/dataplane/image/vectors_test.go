package image

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image/mediatest"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestEditParsing(t *testing.T) {
	for _, name := range []string{"parseJsonOpenAIImagesEdit", "parseMultipartOpenAIImagesEdit"} {
		testvec.RunFile(t, "testdata/vectors/"+name+".json", testvec.Options{}, func(c *testvec.Case) {
			parse := ParseJSONOpenAIImagesEdit
			if name == "parseMultipartOpenAIImagesEdit" {
				parse = ParseMultipartOpenAIImagesEdit
			}
			id, request, msg := parse(testbody.RequestBody(c.JSArg(0).(*jsonx.Object)))
			if msg != "" {
				c.Check(mediatest.Obj("type", "invalid", "message", msg), nil)
				return
			}
			c.Check(mediatest.Obj("type", "ok", "model", id, "request", mediatest.Payload(request)), nil)
		})
	}
}
