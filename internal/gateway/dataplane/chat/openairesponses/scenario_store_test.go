package openairesponses

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/repotest"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type scenarioDB struct {
	mu sync.Mutex
	dump.DumpStore
	raw               *j.Object
	usage             *j.Array
	performanceWrites int
}

func (s *scenarioDB) open() (*repo.Repo, func() error) {
	db := sql.OpenDB(s)
	db.SetMaxOpenConns(1)
	return repo.New(db, repo.Options{}), db.Close
}
func (s *scenarioDB) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (s *scenarioDB) Driver() driver.Driver                        { return s }
func (s *scenarioDB) Open(string) (driver.Conn, error)             { return s, nil }
func (s *scenarioDB) Prepare(q string) (driver.Stmt, error)        { return &scenarioStatement{s, q}, nil }
func (s *scenarioDB) Close() error                                 { return nil }
func (s *scenarioDB) Begin() (driver.Tx, error)                    { return s, nil }
func (s *scenarioDB) Commit() error                                { return nil }
func (s *scenarioDB) Rollback() error                              { return nil }
func (s *scenarioDB) CreateSession(string, string, int64) dump.SpillSession {
	return dump.NewMemorySpillSession()
}

type scenarioStatement struct {
	db *scenarioDB
	q  string
}

func (st *scenarioStatement) NumInput() int { return -1 }
func (st *scenarioStatement) Close() error  { return nil }
func (st *scenarioStatement) Exec(v []driver.Value) (driver.Result, error) {
	st.db.mu.Lock()
	defer st.db.mu.Unlock()
	u := st.db.usage
	switch {
	case strings.Contains(st.q, "INSERT INTO usage_requests("):
		u.Append(j.NewObject(j.M("model", v[1]), j.M("upstream", v[2]), j.M("requests", v[5]), j.M("metrics", j.NewArray())))
	case strings.Contains(st.q, "INSERT INTO usage("):
		arr(asObj(u.At(u.Len()-1)), "metrics").Append(j.NewObject(j.M("metric", v[5]), j.M("quantity", v[6]), j.M("unitPrice", v[7])))
	case strings.Contains(st.q, "performance_"):
		st.db.performanceWrites++
	case strings.Contains(st.q, "last_used_at"):
	default:
		return nil, fmt.Errorf("unexpected write %s", st.q)
	}
	return driver.RowsAffected(1), nil
}

type scenarioRows struct {
	width int
	rows  [][]driver.Value
}

func (r *scenarioRows) Columns() []string { return make([]string, r.width) }
func (r *scenarioRows) Close() error      { return nil }
func (r *scenarioRows) Next(dst []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dst, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}
func scenarioModel(raw *j.Object) *j.Object {
	id := str(raw, "id")
	if id == "" {
		id = "gpt-test"
	}
	m := j.NewObject(j.M("id", id), j.M("kind", "generation"), j.M("upstreamModelId", id+"-wire"), j.M("limits", j.NewObject(j.M("max_output_tokens", j.Int(4096)), j.M("max_context_window_tokens", j.Int(128000)))), j.M("endpoints", j.NewObject(j.M("openaiResponses", j.NewObject()))), j.M("opaqueBlobCompatibilityScope", j.NewObject(j.M("bindToUpstream", true))))
	m.Assign(raw)
	opts := j.NewObject(j.M("instructionRole", "preserve"), j.M("inlineSystem", "keep"), j.M("usageCachedTokensAccounting", "auto"), j.M("vendorDialect", "standard"), j.M("openaiResponsesStore", "preserve"))
	for _, k := range []string{"openaiResponsesCompaction", "openaiResponsesAgentMessages", "openaiResponsesStandaloneToolOutput", "openaiResponsesCustomTools", "openaiResponsesCollaboration", "openaiResponsesImageGeneration", "openaiResponsesWebSearch", "openaiChatCompletionsCustomTools", "anthropicMessagesWebSearch", "geminiGenerateContentWebSearch", "geminiGenerateContentUrlContext"} {
		opts.Set(k, "native")
	}
	opts.Assign(obj(raw, "options"))
	m.Set("options", opts)
	return m
}
func (st *scenarioStatement) Query(args []driver.Value) (driver.Rows, error) {
	rows := &scenarioRows{width: 26}
	if strings.Contains(st.q, "model_alias") {
		rows.width = 11
		for _, v := range arr(st.db.raw, "aliases").All() {
			a := asObj(v)
			if len(args) > 0 && args[0] != a.Field("name") {
				continue
			}
			rows.rows = append(rows.rows, []driver.Value{str(a, "id"), str(a, "name"), "generation", string(contracts.FirstAvailable), "", int64(1), protocol.JSONText(a.Field("targets")), nil, float64(0), "", ""})
		}
		return rows, nil
	}
	if !strings.Contains(st.q, "upstream_models") {
		return nil, fmt.Errorf("unexpected query: %s", st.q)
	}
	ids, err := repotest.ResolutionIDs(st.q, args[0].(string))
	if err != nil {
		return nil, err
	}
	upstreams := arr(st.db.raw, "upstreams")
	if upstreams == nil {
		upstreams = j.NewArray(j.NewObject())
	}
	for i, v := range upstreams.All() {
		u := asObj(v)
		id := str(u, "id")
		if id == "" {
			id = "up_test_1"
		}
		kind := str(u, "kind")
		if kind == "" {
			kind = "custom"
		}
		models := arr(u, "models")
		if models == nil {
			models = j.NewArray(j.NewObject())
		}
		for _, candidate := range models.All() {
			m := scenarioModel(asObj(candidate))
			for _, inputID := range ids {
				if inputID != m.Field("id") {
					continue
				}
				rows.rows = append(rows.rows, []driver.Value{id, kind, id, int64(1), float64(1), float64(i), "", "", int64(1), "{}", nil, "{}", "[]", "[]", nil, nil, nil, nil, nil, nil, nil, int64(0), float64(1), m.Field("id"), int64(0), protocol.JSONText(m)})
			}
		}
	}
	return rows, nil
}

type scenarioBacking struct {
	state  *scenarioState
	cutoff float64
}
type scenarioState struct {
	*memoryBacking
	snapshots map[string]snapshot
	fail      *j.Object
	writes    int64
	trace     func(*j.Array)
}

func (s *scenarioState) create(_ *repo.Repo, started, retention int64, _ platform.FileStore) (backing, error) {
	if retention == 0 {
		return nil, nil
	}
	cutoff, err := repo.OpenAIResponsesStateCutoff(float64(started), float64(retention))
	return &scenarioBacking{s, cutoff}, err
}
func (b *scenarioBacking) durable() bool { return true }
func (b *scenarioBacking) lookupItems(ctx context.Context, key string, ids, hashes []string) ([]storedItem, error) {
	rows, err := b.state.lookupItems(ctx, key, ids, hashes)
	return slices.DeleteFunc(rows, func(r storedItem) bool { return r.RefreshedAt < b.cutoff }), err
}
func (s *scenarioState) maybeFail(method string) error {
	if s.fail.Field("method") == method {
		s.writes++
		if s.writes > integer(s.fail.Field("after")) {
			return errors.New(str(s.fail, "message"))
		}
	}
	return nil
}
func (b *scenarioBacking) insertItems(ctx context.Context, rows []storedItem) error {
	items := j.NewArray()
	for _, r := range rows {
		items.Append(j.NewObject(j.M("id", r.ID), j.M("refreshedAt", j.Float(r.RefreshedAt)), j.M("item", obj(r.Payload, "item"))))
	}
	b.state.trace(j.NewArray("repo.items.insert", items, j.Float(b.cutoff)))
	if err := b.state.maybeFail("insertMany"); err != nil {
		return err
	}
	return b.state.insertItems(ctx, rows)
}
func (b *scenarioBacking) refreshItems(ctx context.Context, rows []storedItem, now float64) error {
	ids := j.NewArray()
	for _, row := range rows {
		ids.Append(row.ID)
	}
	b.state.trace(j.NewArray("repo.items.refresh", ids, j.Float(now)))
	return b.state.refreshItems(ctx, rows, now)
}
func (b *scenarioBacking) lookupSnapshot(_ context.Context, key, id string) (*snapshot, error) {
	row, ok := b.state.snapshots[repo.ScopedOpenAIResponsesKey(key, id)]
	if !ok || row.RefreshedAt < b.cutoff {
		return nil, nil
	}
	return new(row.Clone()), nil
}
func (b *scenarioBacking) insertSnapshot(_ context.Context, row snapshot) error {
	ids := j.NewArray()
	for _, id := range row.ItemIDStrings() {
		ids.Append(id)
	}
	b.state.trace(j.NewArray("repo.snapshots.insert", j.NewObject(j.M("id", row.ID), j.M("itemIds", ids), j.M("refreshedAt", j.Float(row.RefreshedAt)))))
	if err := b.state.maybeFail("insert"); err != nil {
		return err
	}
	b.state.snapshots[repo.ScopedOpenAIResponsesKey(row.APIKeyID, row.ID)] = row.Clone()
	return nil
}
