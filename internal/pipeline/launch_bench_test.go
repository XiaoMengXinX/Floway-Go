package pipeline_test

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

func BenchmarkStageChain(b *testing.B) {
	pass := step("pass", func(_ context.Context, req pipeline.Record, scope stepScope) (pipeline.Record, error) {
		return scope.Next(req).Wait()
	})
	compiled := terminal(b, func(ctx context.Context, _ pipeline.Record, _ stageScope) (pipeline.Record, error) {
		return reply(1), ctx.Err()
	}, pass, pass, pass, pass, pass, pass, pass)
	b.ReportAllocs()
	for b.Loop() {
		h := pipeline.NewHost(b.Context(), pipeline.HostOptions{Assertions: pipeline.AssertNever})
		call := h.Run(compiled, void, nil)
		res, err := call.Wait()
		if err != nil || out.Get(res) != 1 {
			b.Fatalf("run: %v, %v", res, err)
		}
		if err := h.Cancel(call); err != nil {
			b.Fatal(err)
		}
		if err := h.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
