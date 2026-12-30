package sqldb

import (
	"context"
	"database/sql/driver"
	"slices"
	"strings"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Use SQLite's statement API for parameter names and unconverted column values.
type connector string

func (d connector) Driver() driver.Driver { return d }
func (d connector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return d.Open(string(d))
}

type conn struct {
	tls           *libc.TLS
	db            uintptr
	parameterType uintptr
	idle          []idleStatement
	invalid       bool
}

func (connector) Open(path string) (driver.Conn, error) {
	name, err := libc.CString(path)
	if err != nil {
		return nil, err
	}
	tls := libc.NewTLS()
	out := tls.Alloc(8)
	rc := sqlite3.Xsqlite3_open_v2(tls, name, out, sqlite3.SQLITE_OPEN_READWRITE|sqlite3.SQLITE_OPEN_CREATE|sqlite3.SQLITE_OPEN_URI, 0)
	c := &conn{tls: tls, db: libc.AtomicLoadPUintptr(out)}
	tls.Free(8)
	libc.Xfree(tls, name)
	if rc != sqlite3.SQLITE_OK {
		err := c.failure(rc)
		c.Close()
		return nil, err
	}
	sqlite3.Xsqlite3_extended_result_codes(tls, c.db, 1)
	for _, option := range []struct{ key, value int32 }{
		{sqlite3.SQLITE_DBCONFIG_DQS_DDL, 0},
		{sqlite3.SQLITE_DBCONFIG_DQS_DML, 0},
		{sqlite3.SQLITE_DBCONFIG_ENABLE_FKEY, 1},
	} {
		va := libc.NewVaList(option.value, uintptr(0))
		rc := sqlite3.Xsqlite3_db_config(tls, c.db, option.key, va)
		libc.Xfree(tls, va)
		if rc != sqlite3.SQLITE_OK {
			err := c.failure(rc)
			c.Close()
			return nil, err
		}
	}
	if err := c.registerFunctions(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *conn) failure(rc int32) error {
	message := libc.GoString(sqlite3.Xsqlite3_errmsg(c.tls, c.db))
	// A deleted built-in still has an entry in SQLite's overload table.
	for _, fn := range unavailableFunctions {
		if message == "wrong number of arguments to function "+fn+"()" {
			message = "no such function: " + fn
		}
	}
	return &Error{Code: int(rc), Message: message}
}

func (c *conn) Close() error {
	for _, entry := range c.idle {
		entry.Close()
	}
	c.idle = nil
	sqlite3.Xsqlite3_close_v2(c.tls, c.db)
	libc.Xfree(c.tls, c.parameterType)
	c.tls.Close()
	return nil
}

// Wait for an interrupt already in flight before reusing the connection.
func (c *conn) interruptOnCancel(ctx context.Context) func() {
	if ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		tls := libc.NewTLS()
		sqlite3.Xsqlite3_interrupt(tls, c.db)
		tls.Close()
		close(done)
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}

func (c *conn) Begin() (driver.Tx, error) {
	if _, err := c.ExecContext(context.Background(), "BEGIN", nil); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *conn) Commit() error {
	_, err := c.ExecContext(context.Background(), "COMMIT", nil)
	// database/sql releases the connection even when a deferred constraint
	// fails at COMMIT and SQLite keeps the transaction open.
	if err != nil && c.Rollback() == nil {
		if e, ok := err.(*Error); ok {
			e.rolledBack = true
		}
	}
	return err
}

func (c *conn) Rollback() error {
	_, err := c.ExecContext(context.Background(), "ROLLBACK", nil)
	if err != nil {
		c.invalid = sqlite3.Xsqlite3_get_autocommit(c.tls, c.db) == 0
		if e, ok := err.(*Error); ok {
			e.noTransaction = !c.invalid
		}
	}
	return err
}

// A failed rollback can leave later writes inside an abandoned transaction.
func (c *conn) IsValid() bool                      { return !c.invalid }
func (c *conn) ResetSession(context.Context) error { return nil }

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, _, err := c.prepareFirst(ctx, query)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Only direct calls can defer schema validation to the first step.
// Explicit Prepare must report compilation errors before execution.
func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cacheRead := cacheableQuery(query)
	if cacheRead {
		if s, key := c.take(query); s != nil {
			return s.query(ctx, args, key)
		}
	}
	// Prepare uncached reads here too. ErrSkip would make database/sql
	// convert Valuer arguments twice.
	s, single, err := c.prepareFirst(ctx, query)
	if err != nil {
		return nil, err
	}
	var key string
	if single && s.sparse == nil && cacheRead &&
		sqlite3.Xsqlite3_bind_parameter_count(c.tls, s.handle) > 0 &&
		sqlite3.Xsqlite3_stmt_readonly(c.tls, s.handle) != 0 {
		key = strings.Clone(query)
	}
	return s.query(ctx, args, key)
}

func (c *conn) prepareFirst(ctx context.Context, query string) (*stmt, bool, error) {
	sql := jsonx.ToWellFormed(query)
	text, err := libc.CString(sql)
	if err != nil {
		return nil, false, err
	}
	defer libc.Xfree(c.tls, text)
	defer c.interruptOnCancel(ctx)()
	s, tail, err := c.prepare(text)
	if err != nil {
		return nil, false, err
	}
	if s == nil {
		return nil, false, errEmptyStatement
	}
	return s, tail == text+uintptr(len(sql)), nil
}

// Allow for seven recurring gateway reads, four record upserts and a key timestamp update.
// Limit both retained SQL and compiled memory (e.g. SELECT ?32766).
const (
	maxIdleStatements = 12
	maxQueryBytes     = 8 << 10
	maxStatementBytes = 128 << 10
)

type idleStatement struct {
	query string
	*stmt
}

func cacheableQuery(query string) bool {
	if len(query) > maxQueryBytes {
		return false
	}
	query = strings.TrimSpace(query)
	return len(query) >= 6 && strings.EqualFold(query[:6], "SELECT") ||
		len(query) >= 4 && strings.EqualFold(query[:4], "WITH")
}

func (c *conn) take(query string) (*stmt, string) {
	for i, entry := range c.idle {
		if entry.query == query {
			c.idle = slices.Delete(c.idle, i, i+1)
			return entry.stmt, entry.query
		}
	}
	return nil, ""
}

func (s *stmt) release(key string, err error) {
	if err == nil && key != "" &&
		sqlite3.Xsqlite3_clear_bindings(s.tls, s.handle) == sqlite3.SQLITE_OK &&
		sqlite3.Xsqlite3_stmt_status(s.tls, s.handle, sqlite3.SQLITE_STMTSTATUS_MEMUSED, 0) <= maxStatementBytes {
		s.retain(key)
	} else {
		s.Close()
	}
}

func (s *stmt) retain(query string) {
	c := s.conn
	for _, entry := range c.idle {
		if entry.query == query {
			s.Close()
			return
		}
	}
	if len(c.idle) == maxIdleStatements {
		c.idle[0].Close()
		c.idle = slices.Delete(c.idle, 0, 1)
	}
	c.idle = append(c.idle, idleStatement{query, s})
}

// SQLite returns the uncompiled tail, including any following statements.
func (c *conn) prepare(text uintptr) (*stmt, uintptr, error) {
	s, tail, err := c.compile(text)
	if err != nil && (err.Error() == "variable number must be between ?1 and ?32766" || err.Error() == "too many SQL variables") {
		return c.prepareSparse(text)
	}
	return s, tail, err
}

func (c *conn) compile(text uintptr) (*stmt, uintptr, error) {
	out := c.tls.Alloc(16)
	defer c.tls.Free(16)
	if rc := sqlite3.Xsqlite3_prepare_v2(c.tls, c.db, text, -1, out, out+8); rc != sqlite3.SQLITE_OK {
		return nil, 0, c.failure(rc)
	}
	handle := libc.AtomicLoadPUintptr(out)
	if handle == 0 {
		return nil, 0, nil
	}
	return &stmt{conn: c, handle: handle}, libc.AtomicLoadPUintptr(out + 8), nil
}

func (c *conn) ExecContext(ctx context.Context, script string, args []driver.NamedValue) (driver.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cacheWrite := len(args) > 0 && len(script) <= maxQueryBytes &&
		(strings.HasPrefix(script, "INSERT ") || strings.HasPrefix(script, "UPDATE "))
	if cacheWrite {
		if s, key := c.take(script); s != nil {
			if err := s.bindFresh(args); err == nil {
				defer c.interruptOnCancel(ctx)()
				return s.execWrite(ctx, key)
			}
			// No step has run. Compile again so a schema error takes
			// precedence over a binding error, as on a cache miss.
			s.Close()
		}
	}
	text, err := libc.CString(jsonx.ToWellFormed(script))
	if err != nil {
		return nil, err
	}
	defer libc.Xfree(c.tls, text)
	defer c.interruptOnCancel(ctx)()
	end := text + uintptr(len(script))
	for tail := text; tail < end; {
		s, next, err := c.prepare(tail)
		if err != nil {
			return nil, err
		}
		if s == nil {
			break
		}
		if err := s.bindFresh(args); err != nil {
			s.Close()
			return nil, err
		}
		if cacheWrite && tail == text && next == end && s.sparse == nil {
			return s.execWrite(ctx, strings.Clone(script))
		}
		err = s.runToCompletion(ctx)
		s.Close()
		if err != nil {
			return nil, err
		}
		tail = next
	}
	return c.result(), nil
}

func (s *stmt) execWrite(ctx context.Context, key string) (driver.Result, error) {
	err := s.runToCompletion(ctx)
	if err == nil {
		err = s.reset()
	}
	s.release(key, err)
	if err != nil {
		return nil, err
	}
	return s.result(), nil
}

type result struct{ id, changes int64 }

func (c *conn) result() result {
	return result{sqlite3.Xsqlite3_last_insert_rowid(c.tls, c.db), sqlite3.Xsqlite3_changes64(c.tls, c.db)}
}

func (r result) LastInsertId() (int64, error) { return r.id, nil }
func (r result) RowsAffected() (int64, error) { return r.changes, nil }
