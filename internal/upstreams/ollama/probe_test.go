package ollama_test

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	v "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/ollama"
)

type probeRepo struct {
	mu      sync.Mutex
	row     *core.VersionedUpstream
	saves   int
	fetches int
}

func (r *probeRepo) GetByID(context.Context, string) (*core.VersionedUpstream, error) {
	return r.row, nil
}

func (r *probeRepo) SaveState(_ context.Context, _ string, mutate func(j.Value, int64) (j.Value, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next, err := mutate(r.row.State, r.row.Version)
	if err != nil || next == r.row.State {
		return err
	}
	r.row.State = next
	r.saves++
	return nil
}

func TestRefreshAccountMatchesNormalizedSavedConfig(t *testing.T) {
	accountResponse := `{"Plan":"free","Name":"N","Email":"e@example.com"}`
	cases := []struct {
		name   string
		kind   string
		saved  *j.Object
		draft  *j.Object
		expect int
	}{
		{
			name: "whitespace in draft baseUrl", kind: "ollama",
			saved: j.NewObject(j.M("baseUrl", "https://ollama.com")),
			draft: j.NewObject(j.M("baseUrl", " https://ollama.com "), j.M("cloudUsage", false)), expect: 0,
		}, {
			name:   "missing cloudUsage",
			kind:   "ollama",
			saved:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("apiKey", "key")),
			draft:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("apiKey", "key"), j.M("cloudUsage", false)),
			expect: 1,
		},
		{
			name:   "null cloudUsage and apiKey",
			kind:   "ollama",
			saved:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("apiKey", nil), j.M("cloudUsage", nil)),
			draft:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("cloudUsage", false)),
			expect: 1,
		},
		{
			name:   "whitespace in saved baseUrl and apiKey",
			kind:   "ollama",
			saved:  j.NewObject(j.M("baseUrl", " https://ollama.com "), j.M("apiKey", " key ")),
			draft:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("apiKey", "key"), j.M("cloudUsage", false)),
			expect: 1,
		},
		{
			name:   "malformed saved kind",
			kind:   "custom",
			saved:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("apiKey", "key")),
			draft:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("apiKey", "key"), j.M("cloudUsage", false)),
			expect: -1,
		},
		{
			name:   "malformed saved config",
			kind:   "ollama",
			saved:  j.NewObject(j.M("baseUrl", 1)),
			draft:  j.NewObject(j.M("baseUrl", "https://ollama.com"), j.M("cloudUsage", false)),
			expect: -1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &probeRepo{row: &core.VersionedUpstream{
				UpstreamRecord: shared.UpstreamRecord{ID: "u", Kind: tc.kind, Config: tc.saved, State: nil},
				Version:        7,
			}}
			fetches := 0
			fetch := func(_ context.Context, url string, _ httpx.FetchInit) (*httpx.Response, error) {
				fetches++
				if !strings.HasSuffix(url, "/api/me") {
					t.Fatalf("unexpected request %s", url)
				}
				return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(accountResponse))}, nil
			}
			_, err := v.RefreshAccount(t.Context(), "u", tc.draft, fetch, &core.RuntimeRepo{Upstreams: repo}, nil)
			if tc.expect < 0 {
				if err == nil {
					t.Fatal("expected validation error")
				}
				if fetches != 0 || repo.saves != 0 {
					t.Fatalf("fetches=%d saves=%d after validation error", fetches, repo.saves)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if fetches == 0 || repo.saves != tc.expect {
				t.Fatalf("fetches=%d saves=%d, want saves %d", fetches, repo.saves, tc.expect)
			}
		})
	}
}

func TestProbeInputTypes(t *testing.T) {
	n, _ := j.RawNumber("1.0")
	if _, err := v.ParseConfig(n); err == nil || err.Error() != "Malformed ollama upstream config: baseUrl must be a non-empty string" {
		t.Fatal(err)
	}
	if _, err := v.ReadUpstreamState(n); err == nil || err.Error() != "OllamaUpstreamState has unexpected key 'rawJSON'" {
		t.Fatal(err)
	}
	for _, key := range []string{"a\nb", "密钥"} {
		_, err := v.FetchMe(t.Context(), j.NewObject(j.M("apiKey", key)), func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
			t.Fatal("invalid authorization reached fetch")
			return nil, nil
		})
		if err == nil {
			t.Fatal(key)
		}
	}
}
