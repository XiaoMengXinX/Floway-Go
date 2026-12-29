package kimicode

import (
	"context"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func TestProbeConfig(t *testing.T) {
	row := &core.VersionedUpstream{}
	row.Kind = "copilot"
	if _, err := sameConfig(row, j.NewObject()); err == nil || err.Error() != "Expected kimi-code upstream record, got copilot" {
		t.Fatal(err)
	}
	row.Kind = Kind
	row.Config = j.NewObject()
	if _, err := sameConfig(row, j.NewObject()); err == nil {
		t.Fatal("accepted invalid config")
	}
}

func TestNullFastModel(t *testing.T) {
	data := j.NewObject(j.M("fastModelId", nil), j.M("standardModelId", "s"))
	got, err := SelectModel(j.NewObject(j.M("upstreamData", data)), true)
	if err != nil || got == nil || got.ModelID != nil || got.Lane != "fast" {
		t.Fatal(got, err)
	}
}

func TestEmptyBytesContentType(t *testing.T) {
	_, err := Fetch(t.Context(), j.NewObject(), "/", httpx.FetchInit{Body: httpx.BytesBody{}}, func(_ context.Context, _ string, in httpx.FetchInit) (*httpx.Response, error) {
		if v, _ := httpx.NewHeaders(in.Headers).Get("content-type"); v != "application/json" {
			t.Fatal(v)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
