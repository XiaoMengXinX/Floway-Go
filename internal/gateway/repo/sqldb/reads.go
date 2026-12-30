package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"slices"
	"unicode/utf8"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

const maxSafeInteger = 1<<53 - 1

type rows struct {
	*stmt
	ctx         context.Context
	stop        func()
	first, more bool
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.bind(args); err != nil {
		return nil, err
	}
	r := &rows{stmt: s, ctx: ctx, stop: s.interruptOnCancel(ctx)}
	more, err := s.step(ctx)
	if err != nil {
		r.Close()
		return nil, err
	}
	r.first, r.more = true, more
	return r, nil
}

// ColumnNames reports result columns without executing the statement, including
// for writes with a RETURNING clause. db must be opened with Open.
func ColumnNames(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var names []string
	err = c.Raw(func(raw any) error {
		s, _, err := raw.(*conn).prepareFirst(ctx, query)
		if err != nil {
			return err
		}
		defer s.Close()
		names = (&rows{stmt: s}).Columns()
		return nil
	})
	return names, err
}

func (r *rows) Columns() []string {
	names := make([]string, sqlite3.Xsqlite3_column_count(r.tls, r.handle))
	for i := range names {
		names[i] = libc.GoString(sqlite3.Xsqlite3_column_name(r.tls, r.handle, int32(i)))
	}
	return names
}

func (r *rows) Close() error {
	r.stop()
	return r.reset()
}

func (r *rows) Next(cells []driver.Value) error {
	if !r.first && r.more {
		more, err := r.step(r.ctx)
		if err != nil {
			return err
		}
		r.more = more
	}
	r.first = false
	if !r.more {
		return io.EOF
	}
	for i := range cells {
		col := int32(i)
		switch sqlite3.Xsqlite3_column_type(r.tls, r.handle, col) {
		case sqlite3.SQLITE_INTEGER:
			v := sqlite3.Xsqlite3_column_int64(r.tls, r.handle, col)
			if v > maxSafeInteger || v < -maxSafeInteger {
				return jsonx.RangeErrorf("Value is too large to be represented as a JavaScript number: %d", v)
			}
			cells[i] = v
		case sqlite3.SQLITE_FLOAT:
			cells[i] = sqlite3.Xsqlite3_column_double(r.tls, r.handle, col)
		case sqlite3.SQLITE_NULL:
			cells[i] = nil
		case sqlite3.SQLITE_BLOB:
			p := sqlite3.Xsqlite3_column_blob(r.tls, r.handle, col)
			n := int(sqlite3.Xsqlite3_column_bytes(r.tls, r.handle, col))
			data := make([]byte, n)
			copy(data, libc.GoBytes(p, n))
			cells[i] = data
		case sqlite3.SQLITE_TEXT:
			p := sqlite3.Xsqlite3_column_text(r.tls, r.handle, col)
			data := libc.GoBytes(p, int(sqlite3.Xsqlite3_column_bytes(r.tls, r.handle, col)))
			if utf8.Valid(data) {
				cells[i] = string(data)
			} else {
				cells[i] = shared.DecodeUTF8Lossy(data)
			}
		}
	}
	return nil
}

// A direct query owns its statement until the rows are closed.
type queryRows struct {
	driver.Rows
	statement *stmt
	key       string
}

func (s *stmt) query(ctx context.Context, args []driver.NamedValue, key string) (driver.Rows, error) {
	r, err := s.QueryContext(ctx, args)
	if err != nil {
		s.Close()
		return nil, err
	}
	return &queryRows{r, s, key}, nil
}

func (r *queryRows) Columns() []string {
	if r.key == "" {
		return r.Rows.Columns()
	}
	s := r.statement
	// SQLite may recompile at the first step after a schema change.
	// database/sql exposes the returned slice to callers.
	if sqlite3.Xsqlite3_stmt_status(s.tls, s.handle, sqlite3.SQLITE_STMTSTATUS_REPREPARE, 1) != 0 || s.columns == nil {
		s.columns = r.Rows.Columns()
	}
	return slices.Clone(s.columns)
}

func (r *queryRows) Close() error {
	err := r.Rows.Close()
	r.statement.release(r.key, err)
	return err
}
