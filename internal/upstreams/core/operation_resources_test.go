package core_test

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestOperationOKDeclaresOnlyDirectResources(t *testing.T) {
	host := pipeline.NewHost(t.Context(), pipeline.HostOptions{})
	defer host.DrainBackground()
	defer host.Close()
	stream, err := pipeline.NewStream(&host.Scope, pipeline.StreamOptions{}, func(context.Context, *pipeline.Scope, pipeline.Yield[string]) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer host.Discard(stream)
	direct := core.OperationOK(core.ResponseHead{}, stream)
	if got := direct.CarriedResources(); len(got) != 1 || got[0] != stream {
		t.Fatalf("direct stream declaration: %v", got)
	}
	nested := core.OperationOK(core.ResponseHead{}, direct)
	if got := nested.CarriedResources(); len(got) != 0 {
		t.Fatalf("nested declaration: %v", got)
	}
}
