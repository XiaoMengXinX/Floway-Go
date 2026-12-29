package agentsetup

import (
	"context"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// ControlRepository returns the record and revision from the same write.
type ControlRepository interface {
	LatestByUserID(context.Context, int64) (*AgentSetupRecord, error)
	InsertForUser(context.Context, shared.AgentSetupInsertion) (*AgentSetupRecord, error)
	UpdateConfiguration(context.Context, shared.AgentSetupUpdate) (AgentSetupMutation, error)
	RenewLeaseRecord(context.Context, int64, string, int64) (AgentSetupRenewal, error)
}

type AgentSetupControlDeps struct {
	Repository              ControlRepository
	PublicScriptBasePath    string
	GetUserID               func(*http.Request) (int64, error)
	ListSelectableAPIKeyIDs func(context.Context, int64) ([]string, error)
	Now                     func() int64
	Random                  io.Reader
}

func nowMS() int64 { return time.Now().UnixMilli() }

func object(pairs ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(pairs); i += 2 {
		o.Set(pairs[i].(string), pairs[i+1])
	}
	return o
}

func parseConfiguration(ctx context.Context, record *AgentSetupRecord) (shared.AgentSetupConfiguration, error) {
	v, err := zodx.ParseJSON(record.ConfigurationJSON)
	if err != nil {
		return nil, err
	}
	v, err = zodx.Parse(ctx, shared.AgentSetupConfigurationSchema, v)
	if err != nil {
		return nil, err
	}
	return v.(*jsonx.Object), nil
}

func leaseProjection(ctx context.Context, m AgentSetupMutation, base string) (*jsonx.Object, error) {
	record := m.Record
	config, err := parseConfiguration(ctx, record)
	if err != nil {
		return nil, err
	}
	scripts := jsonx.NewObject()
	for _, agent := range []string{"claude", "codex", "omp", "pi"} {
		prefix := base + "/" + record.Token + "/" + agent + "."
		scripts.Set(agent, object("sh", prefix+"sh", "ps1", prefix+"ps1"))
	}
	return object("status", string(m.Status), "token", record.Token, "configuration", config,
		"configurationRevision", jsonx.Float(float64(record.ConfigurationRevision)), "expiresAt", jsonx.Float(float64(record.ExpiresAt)), "scripts", scripts), nil
}

func restorableConfiguration(ctx context.Context, record *AgentSetupRecord, selectable []string) (shared.AgentSetupConfiguration, error) {
	config, err := parseConfiguration(ctx, record)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(selectable, config.Field("apiKeyId").(string)) {
		return nil, nil
	}
	return config, nil
}

func (d AgentSetupControlDeps) create(ctx context.Context, userID int64, key string, selectable []string) (AgentSetupMutation, error) {
	latest, err := d.Repository.LatestByUserID(ctx, userID)
	if err != nil {
		return AgentSetupMutation{}, err
	}
	var config shared.AgentSetupConfiguration
	if latest != nil {
		config, err = restorableConfiguration(ctx, latest, selectable)
		if err != nil {
			return AgentSetupMutation{}, err
		}
	}
	if config == nil {
		config = shared.DefaultAgentSetupConfiguration(key)
	} else {
		config.Set("apiKeyId", key)
	}
	data, err := jsonx.Encode(config)
	if err != nil {
		return AgentSetupMutation{}, err
	}
	now := d.Now()
	record, err := withFreshToken(d.Random, func(token string) (*AgentSetupRecord, error) {
		return d.Repository.InsertForUser(ctx, shared.AgentSetupInsertion{UserID: userID, Token: token, ConfigurationJSON: string(data), Now: now, ExpiresAt: now + setupLeaseTTLMS})
	})
	return AgentSetupMutation{Status: shared.AgentSetupOK, Record: record}, err
}

func (d AgentSetupControlDeps) control(w http.ResponseWriter, r *http.Request, schema zodx.Schema, heartbeat bool) error {
	ctx := r.Context()
	raw, err := zodx.ReadJSONBody(r)
	if err != nil {
		if _, ok := err.(*zodx.RequestError); ok {
			return err
		}
		return &zodx.RequestError{Status: http.StatusBadRequest, Message: "Malformed JSON in request body"}
	}
	v, err := zodx.Parse(ctx, schema, raw)
	if invalid, ok := err.(*zodx.Error); ok {
		return gwruntime.WriteJSON(w, r, 400, invalid.SafeParseFailure())
	}
	if err != nil {
		return err
	}
	body := v.(*jsonx.Object)
	userID, err := d.GetUserID(r)
	if err != nil {
		return err
	}
	token, _ := body.String("token")
	var m AgentSetupMutation
	if heartbeat {
		m, err = d.Repository.RenewLeaseRecord(ctx, userID, token, d.Now()+setupLeaseTTLMS)
	} else {
		selectable, e := d.ListSelectableAPIKeyIDs(ctx, userID)
		if e != nil {
			return e
		}
		create := r.Method == http.MethodPost
		config := body
		if create {
			if len(selectable) == 0 {
				return gwruntime.WriteJSON(w, r, 409, object("status", "no-selectable-key"))
			}
		} else {
			config, _ = body.Object("configuration")
		}
		key, _ := config.String("apiKeyId")
		if !slices.Contains(selectable, key) {
			return gwruntime.WriteError(w, r, 400, "The selected API key is not available on your account.")
		}
		if create {
			m, err = d.create(ctx, userID, key, selectable)
		} else {
			data, e := jsonx.Encode(config)
			if e != nil {
				return e
			}
			revision, _ := jsonx.ReadSafeInteger(body.Field("expectedRevision"))
			now := d.Now()
			m, err = d.Repository.UpdateConfiguration(ctx, shared.AgentSetupUpdate{
				UserID: userID, Token: token, ExpectedRevision: revision, ConfigurationJSON: string(data), Now: now, ExpiresAt: now + setupLeaseTTLMS,
			})
		}
	}
	if err != nil {
		return err
	}
	if m.Status == shared.AgentSetupMissing {
		return gwruntime.WriteJSON(w, r, 409, object("status", "missing"))
	}
	projection, err := leaseProjection(ctx, m, d.PublicScriptBasePath)
	if err != nil {
		return err
	}
	status := 200
	if m.Status == shared.AgentSetupRevisionConflict {
		status = 409
	}
	return gwruntime.WriteJSON(w, r, status, projection)
}

// CreateAgentSetupControlRoutes returns a dispatcher for the authenticated routes.
func CreateAgentSetupControlRoutes(d AgentSetupControlDeps) func(http.ResponseWriter, *http.Request) (bool, error) {
	if d.Now == nil {
		d.Now = nowMS
	}
	return func(w http.ResponseWriter, r *http.Request) (bool, error) {
		path := gwruntime.RequestPath(r)
		switch {
		case path == d.PublicScriptBasePath && r.Method == "POST":
			return true, d.control(w, r, AgentSetupCreateBody, false)
		case path == d.PublicScriptBasePath && r.Method == "PUT":
			return true, d.control(w, r, AgentSetupUpdateBody, false)
		case path == d.PublicScriptBasePath+"/heartbeat" && r.Method == "POST":
			return true, d.control(w, r, AgentSetupHeartbeatBody, true)
		}
		return false, nil
	}
}
