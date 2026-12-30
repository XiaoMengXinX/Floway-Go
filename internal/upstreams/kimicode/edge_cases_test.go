package kimicode

import (
	"context"
	"io"
	"strings"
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

func TestFastModelSharedUpstreamID(t *testing.T) {
	const catalog = `{"data":[
		{"id":"kimi-for-coding","display_name":"K2","context_length":10},
		{"id":"kimi-for-coding","display_name":"K3","context_length":11},
		{"id":"kimi-for-coding-highspeed","display_name":"K2 Highspeed","context_length":12}
	]}`
	config := j.NewObject(j.M("region", "china"), j.M("apiKey", "test"))
	models, err := FetchModels(t.Context(), config, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(catalog))}, nil
	}, DefaultOptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("got %d models, want 2", len(models))
	}
	const fastID = "kimi-for-coding-highspeed"
	for i, id := range []string{"kimi-k2", "kimi-k3"} {
		model := models[i]
		data, _ := model.Object("upstreamData")
		if model.Field("id") != id || data.Field("standardModelId") != "kimi-for-coding" || data.Field("fastModelId") != fastID {
			t.Errorf("model %v: standard=%v, fast=%v", model.Field("id"), data.Field("standardModelId"), data.Field("fastModelId"))
		}
	}
	want := Selection{ModelID: fastID, Lane: "fast"}
	if got, err := SelectOpenAIModel(models[1], "priority"); err != nil || got == nil || *got != want {
		t.Errorf("K3 priority = %v, %v", got, err)
	}
	if got, err := SelectMessagesModel(models[1], "fast"); err != nil || got == nil || *got != want {
		t.Errorf("K3 fast = %v, %v", got, err)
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

func TestResponseServiceTierPreservesProperties(t *testing.T) {
	for _, v := range []j.Value{"xy", j.NewArray("x", "y")} {
		event := j.NewObject(j.M("type", "response.created"), j.M("response", v))
		mapped, err := mappedEvent(core.OpenAIResponses, event, "priority")
		if err != nil {
			t.Fatal(err)
		}
		r, ok := mapped.Object("response")
		if !ok || r.Field("0") != "x" || r.Field("1") != "y" || r.Field("service_tier") != "priority" {
			t.Errorf("response = %v", r)
		}
	}
}

func TestFetchRejectsInvalidKeyBeforeDispatch(t *testing.T) {
	for key, want := range map[string]string{
		"example\nkey":   "Headers.set:",
		"example\x00key": "Headers.set:",
		"example界":       "Cannot convert argument to a ByteString",
	} {
		config := j.NewObject(j.M("region", "china"), j.M("apiKey", key))
		_, err := Fetch(t.Context(), config, "/usages", httpx.FetchInit{}, func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			t.Error("dispatched invalid authorization header")
			return nil, nil
		})
		if _, ok := err.(*j.TypeError); !ok || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "example") {
			t.Errorf("got %v, want TypeError starting with %q", err, want)
		}
	}
}
