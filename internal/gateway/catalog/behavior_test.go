package catalog

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/kimicode"
)

type blockingCatalog struct {
	started chan string
}

func (b blockingCatalog) block(ctx context.Context, name string) error {
	b.started <- name
	<-ctx.Done()
	return context.Cause(ctx)
}

func (b blockingCatalog) List(ctx context.Context) ([]*contracts.ModelAlias, error) {
	return nil, b.block(ctx, "aliases")
}
func (b blockingCatalog) GetByName(ctx context.Context, _ string) (*contracts.ModelAlias, error) {
	return nil, b.block(ctx, "alias")
}
func (b blockingCatalog) ListCatalog(ctx context.Context, _ repo.CatalogFilter) (*repo.UpstreamCatalog, error) {
	return nil, b.block(ctx, "catalog")
}
func (b blockingCatalog) Resolve(ctx context.Context, _ repo.ModelResolution) ([]*repo.ResolvedModel, error) {
	return nil, b.block(ctx, "matches")
}

func TestConcurrentReadsCancel(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"listing", "resolution"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				store := blockingCatalog{started: make(chan string)}
				reader := Reader{Models: store, Aliases: store}
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				result := make(chan error)
				go func() {
					admin := Subject{IsAdmin: true}
					var err error
					if op == "listing" {
						_, err = reader.LoadModels(ctx, admin, nil)
					} else {
						_, err = reader.EnumerateModelCandidates(ctx, CandidateInput{Subject: admin, Model: "m"})
					}
					result <- err
				}()
				first, second := <-store.started, <-store.started
				if first == second {
					t.Errorf("duplicate read: %s", first)
				}
				cause := errors.New("reader left")
				cancel(cause)
				if err := <-result; err != cause {
					t.Errorf("cancellation cause: %v", err)
				}
			})
		})
	}
}

func TestDiscoveryStreams(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		read, write := io.Pipe()
		success := &httpx.Response{Status: 200, Body: read}
		failedBody, failedWriter := io.Pipe()
		fetch := func(_ context.Context, raw string, _ httpx.FetchInit) (*httpx.Response, error) {
			if strings.HasPrefix(raw, "/first") {
				return success, nil
			}
			return &httpx.Response{Status: 403, StatusText: "denied", Body: failedBody, Headers: httpx.NewHeaders([]httpx.HeaderLine{{Name: "x-info", Value: "first value"}})}, nil
		}
		_, err := withRedactedCredentialEcho(fetch, func(request httpx.Fetcher) ([]shared.Model, error) {
			response, err := request(t.Context(), "/first?apiKey=first+value", httpx.FetchInit{})
			check(t, err)
			if response != success {
				t.Fatal("successful response was replaced")
			}
			response.Body.Close()
			if _, err := write.Write([]byte("closed")); !errors.Is(err, io.ErrClosedPipe) {
				t.Errorf("original stream remains open: %v", err)
			}
			go func() {
				defer failedWriter.Close()
				for _, chunk := range []string{"first va", "lue and sec", "ond"} {
					if _, err := io.WriteString(failedWriter, chunk); err != nil {
						t.Error(err)
						return
					}
				}
			}()
			response, err = request(t.Context(), "/second", httpx.FetchInit{Headers: []httpx.HeaderLine{{Name: "authorization", Value: "Bearer second"}}})
			check(t, err)
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			check(t, err)
			info, _ := response.Headers.Get("x-info")
			if string(data) != "[REDACTED] and [REDACTED]" || info != "[REDACTED]" || response.StatusText != "denied" {
				t.Errorf("response: %q, %q, %q", data, info, response.StatusText)
			}
			return nil, errors.New("first value / second")
		})
		if err == nil || err.Error() != "[REDACTED] / [REDACTED]" {
			t.Errorf("discovery error: %v", err)
		}
	})
}

func TestRefreshErrorConversion(t *testing.T) {
	t.Parallel()
	raw, err := jsonx.RawNumber("1.0")
	check(t, err)
	_, err = ModelsRefreshErrorMessage(jsonx.NewArray(raw))
	if _, ok := err.(*jsonx.TypeError); !ok || err.Error() != "Cannot convert object to primitive value" {
		t.Errorf("conversion error: %v", err)
	}
}

func TestRedactedRefreshBodies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		init httpx.FetchInit
		want string
	}{
		{
			"bytes json body",
			httpx.FetchInit{
				Headers: []httpx.HeaderLine{{Name: "content-type", Value: "application/json"}},
				Body:    httpx.BytesBody(`{"refresh_token":"rt-secret"}`),
			},
			"[REDACTED]",
		},
		{
			"bytes form body",
			httpx.FetchInit{
				Headers: []httpx.HeaderLine{{Name: "content-type", Value: "application/x-www-form-urlencoded"}},
				Body:    httpx.BytesBody("grant_type=refresh_token&refresh_token=rt-secret"),
			},
			"[REDACTED]",
		},
		{
			"form body with header",
			httpx.FetchInit{
				Headers: []httpx.HeaderLine{{Name: "content-type", Value: "application/x-www-form-urlencoded"}},
				Body:    httpx.FormBody{BytesBody: httpx.BytesBody("refresh_token=rt-secret"), ContentType: "application/x-www-form-urlencoded;charset=UTF-8"},
			},
			"[REDACTED]",
		},
		{
			"form body with implied content type",
			httpx.FetchInit{
				Body: httpx.FormBody{BytesBody: httpx.BytesBody("refresh_token=rt-secret"), ContentType: "application/x-www-form-urlencoded;charset=UTF-8"},
			},
			"[REDACTED]",
		},
		{
			"mixed-case content type",
			httpx.FetchInit{
				Headers: []httpx.HeaderLine{{Name: "content-type", Value: "Application/JSON"}},
				Body:    httpx.BytesBody(`{"refresh_token":"rt-secret"}`),
			},
			"rt-secret",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetch := func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				return &httpx.Response{Status: 401, Headers: new(httpx.Headers), Body: io.NopCloser(strings.NewReader("rt-secret"))}, nil
			}
			_, err := withRedactedCredentialEcho(fetch, func(request httpx.Fetcher) ([]shared.Model, error) {
				response, err := request(t.Context(), "https://u.test/models", tc.init)
				if err != nil {
					return nil, err
				}
				defer response.Body.Close()
				data, err := io.ReadAll(response.Body)
				if err != nil {
					return nil, err
				}
				if string(data) != tc.want {
					t.Errorf("response body = %q, want %q", data, tc.want)
				}
				return nil, nil
			})
			check(t, err)
		})
	}
}

func TestKimiRefreshRedactsTrimmedKey(t *testing.T) {
	config := jsonx.NewObject(jsonx.M("region", "china"), jsonx.M("apiKey", "example-key \r\n"))
	fetch := func(_ context.Context, _ string, init httpx.FetchInit) (*httpx.Response, error) {
		if value, _ := httpx.NewHeaders(init.Headers).Get("authorization"); value != "Bearer example-key" {
			t.Error("fetcher received an untrimmed authorization header")
		}
		return &httpx.Response{Status: 401, Headers: httpx.NewHeaders(nil), Body: io.NopCloser(strings.NewReader("bad key example-key."))}, nil
	}
	_, err := withRedactedCredentialEcho(fetch, func(request httpx.Fetcher) ([]shared.Model, error) {
		return kimicode.FetchModels(t.Context(), config, request, kimicode.DefaultOptions)
	})
	var unavailable *core.ModelsUnavailableError
	if !errors.As(err, &unavailable) || unavailable.DisplayResponse == nil || unavailable.DisplayResponse.Body != "bad key [REDACTED]." {
		t.Fatalf("unexpected refresh error: %#v", err)
	}
}

func TestClaudeCodeCachedSafeguards(t *testing.T) {
	for _, tc := range []struct {
		revision       int64
		override, want string
	}{{50, "", "native"}, {50, "shim", "shim"}, {49, "", ""}} {
		upstream := &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{Kind: "claude-code", ID: "u"}, ModelsCache: repo.UpstreamModelsCacheState{Revision: &tc.revision}}
		opts := jsonx.NewObject()
		if tc.override != "" {
			opts.Set("anthropicMessagesSafeguards", tc.override)
		}
		model := jsonx.NewObject(jsonx.M("kind", "generation"), jsonx.M("options", opts))
		candidates := buildTargetCandidates([]*repo.ResolvedModel{{Upstream: upstream, Model: model}}, CandidateInput{Kind: "generation"}, map[string]*shared.UpstreamSnapshot{})
		effective, _ := candidates[0].Model.Object("options")
		if got, _ := effective.String("anthropicMessagesSafeguards"); got != tc.want {
			t.Fatalf("revision %d override %q: got %q, want %q", tc.revision, tc.override, got, tc.want)
		}
	}
}
