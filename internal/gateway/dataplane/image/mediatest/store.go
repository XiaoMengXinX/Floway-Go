package mediatest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/repotest"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// The repository exposes concrete stores. The fixture substitutes only their
// database driver and captures the unaggregated metering writes.
type store struct {
	dump.DumpStore
	dump.DumpBroker
	record                        contracts.DumpWriteRecord
	upstreams, usage, performance *j.Array
}

func (s *store) open() (*repo.Repo, func() error) {
	db := sql.OpenDB(s)
	db.SetMaxOpenConns(1)
	return repo.New(db, repo.Options{}), db.Close
}

func (s *store) Connect(context.Context) (driver.Conn, error) { return &conn{s}, nil }

func (s *store) Driver() driver.Driver { return s }

func (s *store) Open(string) (driver.Conn, error) { return &conn{s}, nil }

type conn struct{ store *store }

func (c *conn) Prepare(q string) (driver.Stmt, error) { return &statement{c.store, q}, nil }

func (*conn) Close() error { return nil }

func (c *conn) Begin() (driver.Tx, error) { return c, nil }

func (*conn) Commit() error { return nil }

func (*conn) Rollback() error { return nil }

type statement struct {
	s *store
	q string
}

func (*statement) NumInput() int { return -1 }

func (*statement) Close() error { return nil }

func (st *statement) Exec(v []driver.Value) (driver.Result, error) {
	s := st.s
	switch {
	case strings.Contains(st.q, "INSERT INTO usage_requests("):
		selector, err := j.Parse(v[4].(string))
		if err != nil {
			return nil, err
		}
		s.usage.Append(Obj("keyId", v[0], "model", v[1], "upstream", v[2], "hour", v[3], "pricingSelector", selector, "requests", v[5], "metrics", j.NewArray()))
	case strings.Contains(st.q, "INSERT INTO usage("):
		entry := s.usage.At(s.usage.Len() - 1).(*j.Object)
		Array(entry, "metrics").Append(Obj("metric", v[5], "quantity", v[6], "unitPrice", v[7]))
	case strings.Contains(st.q, "INSERT INTO performance_summary("):
		name := "recordNeutral"
		if v[9] == float64(1) {
			name = "recordZeroOutputError"
		} else if v[10] != float64(1) {
			name = "recordSample"
		}
		s.performance.Append(j.NewArray(name, Obj("hour", v[0], "keyId", v[1], "model", v[2], "upstream", v[3], "operation", v[4], "runtimeLocation", v[5])))
	case strings.Contains(st.q, "last_used_at"):
	default:
		return nil, fmt.Errorf("unexpected media write: %s", st.q)
	}
	return driver.RowsAffected(1), nil
}

type rows struct{ values [][]driver.Value }

func (r *rows) Columns() []string { return make([]string, 26) }

func (r *rows) Close() error { return nil }

func (r *rows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}

func (st *statement) Query(args []driver.Value) (driver.Rows, error) {
	r := &rows{}
	if strings.Contains(st.q, "model_alias") {
		return r, nil
	}
	if !strings.Contains(st.q, "upstream_models") {
		return nil, fmt.Errorf("unexpected media query: %s", st.q)
	}
	ids, err := repotest.ResolutionIDs(st.q, args[0].(string))
	if err != nil {
		return nil, err
	}
	var allowed *j.Array
	if len(args) > 1 {
		list, err := j.Parse(args[1].(string))
		if err != nil {
			return nil, err
		}
		allowed = list.(*j.Array)
	}
	for index, v := range st.s.upstreams.All() {
		u := v.(*j.Object)
		id, kind := Text(u, "id"), Text(u, "kind")
		if kind == "" {
			kind = "custom"
		}
		if allowed != nil && !slices.Contains(allowed.Items(), any(id)) {
			continue
		}
		for _, raw := range Array(u, "models").All() {
			model := raw.(*j.Object)
			for _, inputID := range ids {
				if inputID != model.Field("id") {
					continue
				}
				r.values = append(r.values, []driver.Value{id, kind, id, int64(1), float64(1), float64(index), "", "", int64(1), "{}", nil, "{}", "[]", "[]", nil, nil, nil, nil, nil, nil, nil, int64(0), float64(1), model.Field("id"), int64(0), protocol.JSONText(model)})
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

func frames(events []contracts.DumpStreamEvent) *j.Array {
	a := j.NewArray()
	for _, e := range events {
		f, _ := e.Object("frame")
		if f.Field("type") == "done" {
			a.Append("done")
		} else {
			a.Append(f.Field("event"))
		}
	}
	return a
}

func (s *store) dumpValue() *j.Object {
	m := s.record.Meta
	out := Obj()
	for _, key := range []string{"model", "inputTokens", "outputTokens", "ttftMs", "error", "targetApi"} {
		out.Set(key, m.Field(key))
	}
	u, _ := m.Object("upstream")
	if u != nil {
		out.Set("upstreamId", u.Field("id"))
	} else {
		out.Set("upstreamId", nil)
	}
	response := s.record.Response
	if response.Body.Type == "stream" {
		out.Set("frames", frames(response.Body.Events))
	}
	if up := response.Upstream; up != nil {
		headers := j.NewArray()
		for _, h := range up.Headers {
			headers.Append(j.NewArray(h.Name, h.Value))
		}
		body := Obj("type", up.Body.Type)
		switch up.Body.Type {
		case "stream":
			body.Set("frames", frames(up.Body.Events))
		case "bytes":
			body.Set("body", up.Body.Body.Bytes)
		}
		out.Set("upstream", Obj("status", up.Status, "headers", headers, "body", body))
	}
	return out
}
