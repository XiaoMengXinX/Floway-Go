package websearch

import (
	"context"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestLocalImageSearchProjectionAndUsage(t *testing.T) {
	store := newMockStore(j.NewObject())
	s := store.service().CreateSession(SessionOptions{
		APIKeyID: "key", IncludeSearchActionSources: true,
		Filters: j.NewObject(j.M("maxResults", j.Int(20)), j.M("maxImageResults", j.Int(3)),
			j.M("imageCaption", true), j.M("blockedDomains", j.NewArray("blocked.test"))),
	})
	s.ResponseLength = "short"
	images := j.NewArray(
		imageResult("https://img.test/direct.png", "", "", "", ""),
		imageResult("https://img.test/second.png", "https://publisher.test/article", "", "", "Example"),
		imageResult("https://img.test/third.png", "https://blocked.test/article", "", "", ""),
		imageResult("https://img.test/same.png#asset", "https://IMG.test/same.png#source", "", "", ""),
	)
	backend := &mockBackend{calls: j.NewArray(), spec: j.NewObject(j.M("backendResult", success("images", images)))}
	s.GetBackend = func(context.Context) (*ConfiguredBackend, error) {
		return &ConfiguredBackend{Type: "enabled", Backend: contracts.Jina, Impl: backend}, nil
	}
	commands := j.NewObject(j.M("image_query", j.NewArray(j.NewObject(j.M("q", "example"), j.M("recency", j.Int(4))))))
	if err := AssertLocalWebSearchSupport(commands); err != nil {
		t.Fatal(err)
	}
	op := ParseWebSearchOperations(commands).Ops[0]
	ir, err := ExecuteOperationToIR(t.Context(), op, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	feedback := RenderWebSearchCallOutput(ir)
	for _, required := range []string{"[1] Image: https://img.test/direct.png", "[2] Image: https://img.test/second.png", "Caption: Example", "[3] Image: https://img.test/same.png#asset"} {
		if !strings.Contains(feedback, required) {
			t.Errorf("missing %q from %s", required, feedback)
		}
	}
	if strings.Contains(feedback, "third.png") || strings.Contains(feedback, "#source") {
		t.Errorf("unexpected URL projection: %s", feedback)
	}
	public := array(ir.Field("publicResults"))
	if public.Len() != 1 || object(public.At(0)).Field("source_website_url") != "https://publisher.test/article" || array(ir.Field("results")).Len() != 0 {
		t.Errorf("unexpected public/replay projection: %v", ir)
	}
	if backend.calls.Len() != 1 || arrCallRequest(backend.calls).Field("maxResults") != j.Int(3) || arrCallRequest(backend.calls).Field("recencyDays") != j.Int(4) || store.calls.Len() != 1 {
		t.Errorf("dispatch, independent image limit or usage mismatch: %v; %v", backend.calls, store.calls)
	}
	s.Filters.Set("maxImageResults", j.Int(0))
	ir, err = ExecuteOperationToIR(t.Context(), op, s, nil)
	if err != nil || !strings.Contains(RenderWebSearchCallOutput(ir), "(no results)") || backend.calls.Len() != 1 || store.calls.Len() != 1 {
		t.Errorf("zero image limit contacted backend or billed usage: %v; %v", ir, err)
	}
}

func arrCallRequest(calls *j.Array) *j.Object { return object(array(calls.At(0)).At(1)) }
