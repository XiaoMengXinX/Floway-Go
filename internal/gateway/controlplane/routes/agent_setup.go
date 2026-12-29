// Package routes composes the dashboard and management API.
package routes

import (
	"context"
	"io"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
)

const AgentSetupRoutePath = "/api/setup"

type SetupDeps struct {
	Repo   *repo.Repo
	Now    func() int64
	Random io.Reader
	Log    func(string, string)
}

func agentSetupPublicRoutes(d SetupDeps) routing.Dispatch {
	return agentsetup.CreateAgentSetupPublicRoutes(agentsetup.AgentSetupPublicDeps{
		Repository: d.Repo.AgentSetup, PublicScriptBasePath: AgentSetupRoutePath, Now: d.Now, Log: d.Log,
		UserExists: func(ctx context.Context, id int64) (bool, error) {
			user, err := d.Repo.Users.GetByID(ctx, id)
			return user != nil, err
		},
		ResolveAPIKey: func(ctx context.Context, userID int64, keyID string) (*agentsetup.APIKey, error) {
			key, err := d.Repo.APIKeys.GetByID(ctx, keyID)
			if err != nil || key == nil || key.UserID != userID {
				return nil, err
			}
			return &agentsetup.APIKey{Name: key.Name, Secret: key.Key}, nil
		},
	})
}
func agentSetupControlRoutes(d SetupDeps) gwruntime.Handler {
	dispatch := agentsetup.CreateAgentSetupControlRoutes(agentsetup.AgentSetupControlDeps{
		Repository: d.Repo.AgentSetup, PublicScriptBasePath: AgentSetupRoutePath, Now: d.Now, Random: d.Random,
		GetUserID: func(r *http.Request) (int64, error) {
			user, err := gwruntime.UserFromContext(r.Context())
			if err != nil {
				return 0, err
			}
			return user.ID, nil
		},
		ListSelectableAPIKeyIDs: func(ctx context.Context, userID int64) ([]string, error) {
			keys, err := d.Repo.APIKeys.ListByUserID(ctx, userID)
			if err != nil {
				return nil, err
			}
			ids := make([]string, len(keys))
			for i, key := range keys {
				ids[i] = key.ID
			}
			return ids, nil
		},
	})
	return func(w http.ResponseWriter, r *http.Request) error { _, err := dispatch(w, r); return err }
}

func RegisterAgentSetup(m *routing.Mux, d SetupDeps) {
	m.Setup = agentSetupPublicRoutes(d)
	control := agentSetupControlRoutes(d)
	m.Auth("POST", AgentSetupRoutePath, control)
	m.Auth("PUT", AgentSetupRoutePath, control)
	m.Auth("POST", AgentSetupRoutePath+"/heartbeat", control)
}
