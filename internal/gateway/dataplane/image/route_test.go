package image

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chat/geminigeneratecontent"
	mt "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/image/mediatest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"testing"
)

func TestRoute(t *testing.T) {
	r := NewRoutes(geminigeneratecontent.Target)
	scenario := mt.Scenario(mt.Routes{
		"openaiImagesGenerations": r.Generations, "openaiImagesEdits": r.Edits,
		"sub:openaiImagesGenerations": {Pipeline: r.GenerationsSubRequest},
		"sub:openaiImagesEdits":       {Pipeline: r.EditsSubRequest},
	})
	for _, file := range []string{"openaiImagesGenerations", "openaiImagesEdits", "shared-generations", "shared-edits", "subRequests"} {
		testvec.RunFile(t, "testdata/vectors/scenario-"+file+".json", mt.Options, scenario)
	}
}
