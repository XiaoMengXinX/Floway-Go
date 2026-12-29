package agentsetup

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/agentsetup/shared"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type thrown struct{ value any }

func (t thrown) Error() string    { return "thrown" }
func (t thrown) ThrownValue() any { return t.value }

type mockLeases struct {
	rows       []*AgentSetupRecord
	collisions int64
	failure    error
}

func (m *mockLeases) FindByToken(_ context.Context, token string) (*AgentSetupRecord, error) {
	if m.failure != nil {
		return nil, m.failure
	}
	for _, r := range m.rows {
		if r.Token == token {
			return r, nil
		}
	}
	return nil, nil
}
func (m *mockLeases) LatestByUserID(_ context.Context, id int64) (*AgentSetupRecord, error) {
	var latest *AgentSetupRecord
	for _, r := range m.rows {
		if r.UserID != id {
			continue
		}
		if latest == nil || cmp.Or(cmp.Compare(r.UpdatedAt, latest.UpdatedAt), cmp.Compare(r.CreatedAt, latest.CreatedAt), jsonx.Compare(r.Token, latest.Token)) > 0 {
			latest = r
		}
	}
	return latest, m.failure
}
func (m *mockLeases) InsertForUser(ctx context.Context, in shared.AgentSetupInsertion) (*AgentSetupRecord, error) {
	if m.collisions > 0 {
		m.collisions--
		return nil, &AgentSetupTokenCollisionError{}
	}
	if exists, _ := m.FindByToken(ctx, in.Token); exists != nil {
		return nil, &AgentSetupTokenCollisionError{}
	}
	m.rows = slices.DeleteFunc(m.rows, func(r *AgentSetupRecord) bool { return r.UserID == in.UserID && r.ExpiresAt <= in.Now })
	r := &AgentSetupRecord{Token: in.Token, UserID: in.UserID, ConfigurationJSON: in.ConfigurationJSON, ConfigurationRevision: 1, CreatedAt: in.Now, UpdatedAt: in.Now, ExpiresAt: in.ExpiresAt}
	m.rows = append(m.rows, r)
	return r, nil
}
func (m *mockLeases) owned(ctx context.Context, id int64, token string) AgentSetupMutation {
	r, _ := m.FindByToken(ctx, token)
	if r == nil || r.UserID != id {
		return AgentSetupMutation{Status: shared.AgentSetupMissing}
	}
	return AgentSetupMutation{Status: shared.AgentSetupOK, Record: r}
}
func (m *mockLeases) UpdateConfiguration(ctx context.Context, in shared.AgentSetupUpdate) (AgentSetupMutation, error) {
	result := m.owned(ctx, in.UserID, in.Token)
	if r := result.Record; r != nil {
		if r.ConfigurationRevision != in.ExpectedRevision {
			result.Status = shared.AgentSetupRevisionConflict
		} else {
			r.ConfigurationJSON = in.ConfigurationJSON
			r.ConfigurationRevision++
			r.UpdatedAt = in.Now
			r.ExpiresAt = in.ExpiresAt
		}
	}
	return result, nil
}
func (m *mockLeases) RenewLeaseRecord(ctx context.Context, id int64, token string, expiresAt int64) (AgentSetupRenewal, error) {
	result := m.owned(ctx, id, token)
	if result.Record != nil {
		result.Record.ExpiresAt = expiresAt
	}
	return result, nil
}

func newLeases(raw *jsonx.Object) *mockLeases {
	m := &mockLeases{collisions: number(raw, "collide")}
	if e := obj(raw, "fail"); e != nil {
		if v, ok := e.Get("thrown"); ok {
			m.failure = thrown{v}
		} else {
			m.failure = failure{cmp.Or(str(e, "name"), "Error"), str(e, "message")}
		}
	}
	for _, v := range arr(raw, "rows").All() {
		r := v.(*jsonx.Object)
		m.rows = append(m.rows, &AgentSetupRecord{
			Token: str(r, "token"), UserID: number(r, "userId"), ConfigurationJSON: str(r, "configurationJson"),
			ConfigurationRevision: number(r, "configurationRevision"), ExpiresAt: number(r, "expiresAt"),
			CreatedAt: number(r, "createdAt"), UpdatedAt: number(r, "updatedAt"),
		})
	}
	return m
}

func (m *mockLeases) values() *jsonx.Array {
	rows := jsonx.NewArray()
	for _, r := range m.rows {
		rows.Append(object("token", r.Token, "userId", r.UserID, "configurationJson", r.ConfigurationJSON,
			"configurationRevision", r.ConfigurationRevision, "expiresAt", r.ExpiresAt, "createdAt", r.CreatedAt, "updatedAt", r.UpdatedAt))
	}
	return rows
}

type tokenBytes int

func (i *tokenBytes) Read(p []byte) (int, error) {
	for j := range p {
		p[j] = byte(int(*i)*37 + j*11 + 1)
	}
	*i++
	return len(p), nil
}

func writeTestError(w http.ResponseWriter, r *http.Request, err error) error {
	if e, ok := err.(*zodx.RequestError); ok {
		return gwruntime.WriteJSON(w, r, e.Status, object("$httpException", object("status", jsonx.Int(int64(e.Status)), "message", e.Message)))
	}
	return gwruntime.WriteJSON(w, r, 500, object("$unhandled", object("name", testvec.ErrorName(err), "message", err.Error())))
}

func checkBody(c *testvec.Case, expected *jsonx.Object, body string) {
	script := obj(expected, "body")
	if script == nil {
		c.Diff("body", expected.Field("body"), body)
		return
	}
	var suffix string
	switch then := str(script, "then"); then {
	case "pi extension":
		suffix = SetupNodePiExtension
	case "omp extension":
		suffix = SetupNodeOmpExtension
	default:
		parts := strings.Split(then, ".")
		suffix = SetupScriptBodies[parts[1]][parts[2]]
	}
	if body != str(script, "prefix")+suffix {
		c.Error("script bytes differ from prefix and asset")
	}
	for k, v := range digest(body).All() {
		c.Diff(k, script.Field(k), v)
	}
}

// net/http requires a valid URL even when the incoming path contains a bare percent sign.
var escapeOrPercent = regexp.MustCompile("%[0-9a-fA-F]{2}|%")

func routesVector(c *testvec.Case) {
	db := newLeases(c.Raw)
	now := number(c.Raw, "now")
	clock := func() int64 { return now }
	var logs *jsonx.Array
	const base = "/api/setup"
	public := CreateAgentSetupPublicRoutes(AgentSetupPublicDeps{
		Repository: db, PublicScriptBasePath: base, Now: clock,
		UserExists: func(ctx context.Context, id int64) (bool, error) {
			return slices.Contains(arr(c.Raw, "users").Items(), any(jsonx.Int(id))), nil
		},
		ResolveAPIKey: func(ctx context.Context, id int64, key string) (*APIKey, error) {
			k := obj(obj(c.Raw, "keys"), key)
			if k == nil || number(k, "userId") != id {
				return nil, nil
			}
			return &APIKey{Name: str(k, "name"), Secret: str(k, "secret")}, nil
		},
		Log: func(msg, diag string) {
			if name, _, ok := strings.Cut(diag, "\n    at "); ok {
				diag = name + "\n<frames>"
			}
			logs.Append(jsonx.NewArray(msg, diag))
		},
	})
	control := CreateAgentSetupControlRoutes(AgentSetupControlDeps{
		Repository: db, PublicScriptBasePath: base, Now: clock, Random: new(tokenBytes),
		GetUserID:               func(*http.Request) (int64, error) { return 2, nil },
		ListSelectableAPIKeyIDs: func(context.Context, int64) ([]string, error) { return stringsOf(arr(c.Raw, "selectable")), nil },
	})
	for i, v := range arr(c.Raw, "steps").All() {
		step := v.(*jsonx.Object)
		if step.Has("advance") {
			now += number(step, "advance")
			continue
		}
		req, want := obj(step, "request"), obj(step, "response")
		logs = jsonx.NewArray()
		w := httptest.NewRecorder()
		path := escapeOrPercent.ReplaceAllStringFunc(str(req, "path"), func(run string) string {
			if run == "%" {
				return "%25"
			}
			return run
		})
		r := httptest.NewRequestWithContext(c.Context(), str(req, "method"), path, strings.NewReader(str(req, "body")))
		for k, h := range obj(req, "headers").All() {
			r.Header.Set(k, h.(string))
		}
		handled, err := public(w, r)
		reached := !handled && err == nil
		if reached {
			handled, err = control(w, r)
		}
		if err != nil {
			must(c, writeTestError(w, r, err))
		} else if !handled {
			w.Header().Set("Content-Type", "text/plain; charset=UTF-8")
			w.WriteHeader(404)
			if r.Method != "HEAD" {
				w.WriteString("404 Not Found")
			}
		}
		if reached != (want.Field("reachedDownstream") == true) {
			c.Errorf("step %d downstream=%v", i, reached)
		}
		headers := jsonx.NewArray()
		for _, key := range slices.Sorted(maps.Keys(w.Header())) {
			headers.Append(jsonx.NewArray(strings.ToLower(key), w.Header().Get(key)))
		}
		c.Diff("headers", want.Field("headers"), headers)
		c.Diff("status", want.Field("status"), w.Code)
		checkBody(c, want, w.Body.String())
		expected := arr(step, "stderr")
		if expected == nil {
			expected = jsonx.NewArray()
		}
		c.Diff("stderr", expected, logs)
	}
	c.Diff("rowsAfter", c.Raw.Field("rowsAfter"), db.values())
}
