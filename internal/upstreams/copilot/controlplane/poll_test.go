package controlplane

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestPollErrorDescription(t *testing.T) {
	a := action{host: "github.com", path: pollPath, fetch: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
		h := httpx.NewHeaders(nil)
		h.Set("content-type", "application/json")
		return &httpx.Response{Status: 400, Headers: h, Body: io.NopCloser(strings.NewReader(`{"error":"pending","error_description":4}`))}, nil
	}}
	status, out, err := a.poll(t.Context(), "code")
	if err != nil || status != 400 || !j.Equal(out, j.NewObject(j.M("status", "error"), j.M("error", j.Int(4)))) {
		t.Fatal(status, out, err)
	}
}
