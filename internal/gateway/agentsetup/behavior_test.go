package agentsetup

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestParallelScriptResponses(t *testing.T) {
	t.Parallel()
	leases := new(mockLeases)
	for _, key := range []string{"one", "two"} {
		config, err := jsonx.Encode(shared.DefaultAgentSetupConfiguration(key))
		must(t, err)
		leases.rows = append(leases.rows, &AgentSetupRecord{Token: key, ConfigurationJSON: string(config), ExpiresAt: 1})
	}
	serve := CreateAgentSetupPublicRoutes(AgentSetupPublicDeps{
		Repository: leases, PublicScriptBasePath: "/api/setup", Now: func() int64 { return 0 },
		UserExists: func(context.Context, int64) (bool, error) { return true, nil },
		ResolveAPIKey: func(_ context.Context, _ int64, id string) (*APIKey, error) {
			return &APIKey{Name: id, Secret: "synthetic-" + id}, nil
		},
	})
	var wg sync.WaitGroup
	for _, row := range leases.rows {
		wg.Go(func() {
			req := httptest.NewRequestWithContext(t.Context(), "GET", "/api/setup/"+row.Token+"/codex.sh", nil)
			w := httptest.NewRecorder()
			handled, err := serve(w, req)
			if err != nil || !handled || w.Code != 200 {
				t.Errorf("handled=%t status=%d err=%v", handled, w.Code, err)
				return
			}
			if !strings.HasPrefix(w.Body.String(), "set +x\nSETUP_API_KEY='synthetic-"+row.Token+"'\n") {
				t.Error("wrong lease for script")
			}
		})
	}
	wg.Wait()
}

func TestCanceledLeaseLookup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("request ended")
	cancel(cause)
	repo := &mockLeases{rows: []*AgentSetupRecord{{Token: "key", ExpiresAt: 1}}}
	d := AgentSetupPublicDeps{Repository: repo, Now: func() int64 { return 0 },
		UserExists: func(ctx context.Context, id int64) (bool, error) { return false, context.Cause(ctx) },
	}
	if lease, err := d.resolveServeableLease(ctx, "key"); lease != nil || err != cause {
		t.Fatalf("lease=%v error=%v", lease, err)
	}
}

func TestSourceMappingConflict(t *testing.T) {
	t.Parallel()
	_, err := sourceFiles([]section{{Name: "DOC", File: "a"}, {Name: "DOC", File: "b"}})
	if err == nil || err.Error() != "DOC maps to both a and b" {
		t.Fatalf("got %v", err)
	}
}
