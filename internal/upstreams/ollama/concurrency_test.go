package ollama_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama"
)

func TestProbeFailureLeavesOtherRequestRunning(t *testing.T) {
	for _, path := range []string{"/usage", "/balance"} {
		t.Run(path[1:], func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
				failure := errors.New(path + " failed")
				fetch := func(ctx context.Context, url string, _ httpx.FetchInit) (*httpx.Response, error) {
					if strings.HasSuffix(url, path) {
						<-started
						return nil, failure
					}
					close(started)
					<-release
					defer close(finished)
					if err := context.Cause(ctx); err != nil {
						t.Errorf("other request canceled: %v", err)
					}
					return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				_, err := v.RefreshUsageProbe(ctx, "", j.NewObject(j.M("baseUrl", "https://example.invalid")), fetch, nil, nil)
				cancel()
				close(release)
				<-finished
				if err != failure {
					t.Fatalf("got %v, want %v", err, failure)
				}
			})
		})
	}
}

func TestCatalogKeepsTagOrderWhenShowsFinishInReverse(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		second := make(chan struct{})
		fetch := func(_ context.Context, url string, init httpx.FetchInit) (*httpx.Response, error) {
			body := `{"models":[{"name":"first"},{"name":"second"}]}`
			if strings.HasSuffix(url, "/show") {
				if string(init.Body.(httpx.BytesBody)) == `{"name":"first"}` {
					<-second
					body = `{"capabilities":["vision"]}`
				} else {
					close(second)
					body = `{"capabilities":["thinking"]}`
				}
			}
			return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		models, err := v.FetchCatalog(t.Context(), j.NewObject(j.M("baseUrl", "https://example.invalid")), fetch)
		if err != nil || len(models) != 2 || models[0].ID != "first" || models[0].Capabilities[0] != "vision" || models[1].ID != "second" || models[1].Capabilities[0] != "thinking" {
			t.Fatalf("models %#v, error %v", models, err)
		}
	})
}
