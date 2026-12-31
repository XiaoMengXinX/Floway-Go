package anthropicmessages

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common/testbody"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/repotest"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// The repository exposes concrete stores. The fixture substitutes only their
// database driver and captures the unaggregated metering writes.
type store struct {
	dump.DumpStore
	dump.DumpBroker
	record                                 contracts.DumpWriteRecord
	aliases, upstreams, usage, performance *j.Array
}

func (s *store) open() (*repo.Repo, func() error) {
	db := sql.OpenDB(s)
	db.SetMaxOpenConns(1)
	return repo.New(db, repo.Options{}), db.Close
}

func (s *store) Connect(context.Context) (driver.Conn, error) { return &conn{s}, nil }
func (s *store) Driver() driver.Driver                        { return s }
func (s *store) Open(string) (driver.Conn, error)             { return &conn{s}, nil }

type conn struct{ store *store }

func (c *conn) Prepare(q string) (driver.Stmt, error) { return &statement{c.store, q}, nil }
func (*conn) Close() error                            { return nil }
func (c *conn) Begin() (driver.Tx, error)             { return c, nil }
func (*conn) Commit() error                           { return nil }
func (*conn) Rollback() error                         { return nil }

type statement struct {
	s *store
	q string
}

func (*statement) NumInput() int { return -1 }
func (*statement) Close() error  { return nil }
func (st *statement) Exec(v []driver.Value) (driver.Result, error) {
	s := st.s
	switch {
	case strings.Contains(st.q, "INSERT INTO usage_requests("):
		selector, err := j.Parse(v[4].(string))
		if err != nil {
			return nil, err
		}
		s.usage.Append(fields("keyId", v[0], "model", v[1], "upstream", v[2], "hour", v[3], "pricingSelector", selector, "requests", coretest.Value(v[5]), "metrics", j.NewArray()))
	case strings.Contains(st.q, "INSERT INTO usage("):
		entry := s.usage.At(s.usage.Len() - 1).(*j.Object)
		array(entry.Field("metrics")).Append(fields("metric", v[5], "quantity", v[6], "unitPrice", v[7]))
	case strings.Contains(st.q, "INSERT INTO performance_summary("):
		name := "recordNeutral"
		if v[9] == float64(1) {
			name = "recordZeroOutputError"
		} else if v[10] != float64(1) {
			name = "recordSample"
		}
		data := fields("hour", v[0], "keyId", v[1], "model", v[2], "upstream", v[3], "operation", v[4], "runtimeLocation", v[5])
		if name == "recordSample" {
			data.Set("success", v[7] == float64(1))
			data.Set("ttftMs", j.Float(v[12].(float64)))
			if v[11] != float64(0) {
				data.Set("tpotUs", j.Float(v[13].(float64)))
			}
		}
		s.performance.Append(j.NewArray(name, data))
	case strings.Contains(st.q, "INSERT INTO performance_buckets("):
	case strings.Contains(st.q, "last_used_at"):
	default:
		return nil, fmt.Errorf("unexpected fixture write: %s", st.q)
	}
	return driver.RowsAffected(1), nil
}

type rows struct {
	width  int
	values [][]driver.Value
}

func (r *rows) Columns() []string { return make([]string, r.width) }
func (r *rows) Close() error      { return nil }
func (r *rows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}

func (st *statement) Query(args []driver.Value) (driver.Rows, error) {
	r := &rows{width: 26}
	if strings.Contains(st.q, "model_alias") {
		r.width = 11
		for _, v := range st.s.aliases.Items() {
			a := object(v)
			if len(args) > 0 && args[0] != a.Field("name") {
				continue
			}
			r.values = append(r.values, []driver.Value{a.Field("name"), a.Field("name"), "generation", string(contracts.FirstAvailable), "", int64(1), protocol.JSONText(a.Field("targets")), nil, float64(0), "", ""})
		}
		return r, nil
	}
	if strings.HasPrefix(st.q, "SELECT id, kind, name, hue, model_prefix,") || strings.HasPrefix(st.q, "SELECT m.upstream_id, m.model_json FROM upstreams AS u CROSS JOIN") {
		listModels := strings.HasPrefix(st.q, "SELECT m.")
		r.width = 7
		if listModels {
			r.width = 2
		}
		for _, v := range st.s.upstreams.Items() {
			u := object(v)
			id := str(u, "id")
			if len(args) > 0 {
				allowed, err := j.Parse(args[0].(string))
				if err != nil {
					return nil, err
				}
				if !slices.Contains(array(allowed).Items(), any(id)) {
					continue
				}
			}
			if listModels {
				for _, m := range array(u.Field("models")).Items() {
					r.values = append(r.values, []driver.Value{id, protocol.JSONText(model(object(m)))})
				}
			} else {
				r.values = append(r.values, []driver.Value{id, "custom", id, float64(1), nil, nil, nil})
			}
		}
		return r, nil
	}
	if !strings.Contains(st.q, "upstream_models") {
		return nil, fmt.Errorf("unexpected fixture query: %s", st.q)
	}
	ids, err := repotest.ResolutionIDs(st.q, args[0].(string))
	if err != nil {
		return nil, err
	}
	var allowed *j.Array
	if strings.Contains(st.q, "AND u.id = (SELECT ?)") {
		allowed = j.NewArray(args[1])
	} else if len(args) > 1 {
		list, err := j.Parse(args[1].(string))
		if err != nil {
			return nil, err
		}
		allowed = list.(*j.Array)
	}
	for index, v := range st.s.upstreams.All() {
		u := v.(*j.Object)
		id, kind := str(u, "id"), str(u, "kind")
		if kind == "" {
			kind = "custom"
		}
		if allowed != nil && !slices.Contains(allowed.Items(), any(id)) {
			continue
		}
		for _, raw := range array(u.Field("models")).All() {
			model := model(object(raw))
			for _, inputID := range ids {
				if inputID != model.Field("id") {
					continue
				}
				r.values = append(r.values, []driver.Value{id, kind, id, int64(1), float64(1), float64(index), "", "", int64(1), protocol.JSONText(fields("baseUrl", "https://"+id+".example/v1")), nil, "{}", "[]", "[]", nil, nil, nil, nil, nil, nil, nil, int64(0), float64(1), model.Field("id"), int64(0), protocol.JSONText(model)})
			}
		}
	}
	return r, nil
}

func (*store) CreateSession(string, string, int64) dump.SpillSession {
	return dump.NewMemorySpillSession()
}

func (s *store) Put(_ context.Context, _ string, r contracts.DumpWriteRecord) error {
	s.record = r
	return nil
}

func (*store) Publish(context.Context, string, contracts.DumpMetadata) error { return nil }
func (*store) GetByID(_ context.Context, id string) (*repo.StoredUpstream, error) {
	return &repo.StoredUpstream{UpstreamRecord: shared.UpstreamRecord{ID: id}}, nil
}

func (d *store) value() *j.Object {
	return testbody.ChatDump(d.record)
}
