package agentsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestControlBodyReadError(t *testing.T) {
	t.Parallel()
	handle := CreateAgentSetupControlRoutes(AgentSetupControlDeps{PublicScriptBasePath: "/api/setup"})
	for _, route := range []struct{ method, path string }{{"POST", "/api/setup"}, {"PUT", "/api/setup"}, {"POST", "/api/setup/heartbeat"}} {
		req := httptest.NewRequestWithContext(t.Context(), route.method, route.path, iotest.ErrReader(errors.New("read failed")))
		req.Header.Set("Content-Type", "application/json")
		handled, err := handle(httptest.NewRecorder(), req)
		e, ok := err.(*zodx.RequestError)
		if !handled || !ok || e.Status != 400 || e.Message != "Malformed JSON in request body" {
			t.Errorf("%s %s handled=%t err=%v", route.method, route.path, handled, err)
		}
	}
}

func TestPublicLeaseTokenEscapes(t *testing.T) {
	t.Parallel()
	config, err := jsonx.Encode(shared.DefaultAgentSetupConfiguration("key"))
	must(t, err)
	db := &mockLeases{rows: []*AgentSetupRecord{{Token: "a/b%FF", ConfigurationJSON: string(config), ExpiresAt: 1}}}
	serve := CreateAgentSetupPublicRoutes(AgentSetupPublicDeps{
		Repository: db, PublicScriptBasePath: "/api/setup", Now: func() int64 { return 0 },
		UserExists: func(context.Context, int64) (bool, error) { return true, nil },
		ResolveAPIKey: func(context.Context, int64, string) (*APIKey, error) {
			return &APIKey{Name: "test", Secret: "synthetic"}, nil
		},
	})
	w := httptest.NewRecorder()
	handled, err := serve(w, httptest.NewRequestWithContext(t.Context(), "HEAD", "/api/setup/a%2Fb%FF/pi.sh", nil))
	if !handled || err != nil || w.Code != 200 {
		t.Fatalf("handled=%t status=%d err=%v", handled, w.Code, err)
	}
}

func TestWrappedCollision(t *testing.T) {
	t.Parallel()
	wrapped := fmt.Errorf("wrapper: %w", &AgentSetupTokenCollisionError{})
	attempts := 0
	_, err := withFreshToken(bytes.NewReader(make([]byte, 64)), func(string) (*AgentSetupRecord, error) {
		attempts++
		if attempts == 1 {
			return nil, wrapped
		}
		return &AgentSetupRecord{}, nil
	})
	if err != wrapped || attempts != 1 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

func TestHeartbeatNumberPrecision(t *testing.T) {
	t.Parallel()
	const large = 9007199254740993
	config, err := jsonx.Encode(shared.DefaultAgentSetupConfiguration("key"))
	must(t, err)
	record := &AgentSetupRecord{Token: "t", UserID: 2, ConfigurationRevision: large, ConfigurationJSON: string(config)}
	handle := CreateAgentSetupControlRoutes(AgentSetupControlDeps{
		PublicScriptBasePath: "/api/setup", Repository: &mockLeases{rows: []*AgentSetupRecord{record}},
		GetUserID: func(*http.Request) (int64, error) { return 2, nil },
		Now:       func() int64 { return large - setupLeaseTTLMS },
	})
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/api/setup/heartbeat", strings.NewReader(`{"token":"t"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handled, err := handle(w, req)
	if !handled || err != nil || w.Code != 200 || !strings.Contains(w.Body.String(), `"configurationRevision":9007199254740992,"expiresAt":9007199254740992`) {
		t.Fatalf("handled=%t status=%d body=%s err=%v", handled, w.Code, w.Body, err)
	}
}

func TestDiagnosticsThrownTypes(t *testing.T) {
	t.Parallel()
	for kind, v := range map[string]any{"bigint": big.NewInt(1), "function": func(string) {}, "undefined": jsonx.Undefined} {
		if got := publicErrorDiagnostics(thrown{v}, "synthetic"); got != "Thrown value type: "+kind {
			t.Errorf("%s: %q", kind, got)
		}
	}
}
