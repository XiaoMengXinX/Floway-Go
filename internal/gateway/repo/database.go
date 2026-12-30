package repo

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// ErrMissingChanges indicates that a SQL adapter omitted meta.changes.
var ErrMissingChanges = errors.New("SQL adapter omitted meta.changes")

// sqlNow is the current time as SQLite writes it.
const sqlNow = `strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`

// database is what the stores of this package share.
type database struct {
	db              *sql.DB
	records         recordQueue
	now             func() time.Time
	random          io.Reader
	beforeOperation func(context.Context, string) error
}

func (d *database) before(ctx context.Context, operation string) error {
	if d.beforeOperation == nil {
		return nil
	}
	return d.beforeOperation(ctx, operation)
}

func (d *database) isoNow() string { return isoTime(d.now()) }

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (d *database) randomBytes(n int) ([]byte, error) {
	data := make([]byte, n)
	_, err := io.ReadFull(d.random, data)
	return data, err
}

func randomHex(random io.Reader, n int) (string, error) {
	data := make([]byte, n)
	_, err := io.ReadFull(random, data)
	return hex.EncodeToString(data), err
}

// Statement is a SQL statement with its parameters.
type Statement struct {
	SQL  string
	Args []any
}

func statement(query string, args ...any) Statement { return Statement{query, args} }

// RunStatements executes statements in one transaction and returns how many rows
// each has changed. If one fails, none has an effect.
func RunStatements(ctx context.Context, db *sql.DB, statements []Statement) ([]int64, error) {
	prepared := make([]BoundStatement, len(statements))
	for i, s := range statements {
		stmt, err := db.PrepareContext(ctx, s.SQL)
		if err != nil {
			return nil, sqldb.AsError(err)
		}
		defer stmt.Close()
		prepared[i] = BoundStatement{Stmt: stmt, Args: s.Args}
	}
	return RunPreparedBatch(ctx, db, prepared)
}

// BoundStatement associates independent arguments with a reusable SQL statement.
type BoundStatement struct {
	Stmt *sql.Stmt
	Args []any
}

// Run executes a bound statement and returns its direct change count.
func (s BoundStatement) Run(ctx context.Context) (int64, error) {
	result, err := s.Stmt.ExecContext(ctx, bindArgs(s.Args)...)
	if err != nil {
		return 0, sqldb.AsError(err)
	}
	return result.RowsAffected()
}

// RunPreparedBatch executes the bindings in order within one transaction.
// A nil Stmt represents a statement from an incompatible adapter.
func RunPreparedBatch(ctx context.Context, db *sql.DB, statements []BoundStatement) ([]int64, error) {
	if len(statements) == 0 {
		return []int64{}, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, sqldb.AsError(err)
	}
	defer tx.Rollback()
	changes := make([]int64, len(statements))
	for i, s := range statements {
		if s.Stmt == nil {
			return nil, errors.New("NodeSqliteDatabase.batch received a statement from a different database adapter")
		}
		s.Stmt = tx.StmtContext(ctx, s.Stmt)
		if changes[i], err = s.Run(ctx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, sqldb.AsError(err)
	}
	return changes, nil
}

// batchDriver runs bound statements on an adapter with its own transaction
// boundary. Each result is the corresponding optional meta.changes value.
type batchDriver interface {
	Batch(context.Context, []Statement) ([]jsonx.Value, error)
}

func (d *database) batch(ctx context.Context, statements ...Statement) ([]int64, error) {
	return d.runBatch(ctx, statements, nil)
}

func (d *database) runBatch(ctx context.Context, statements []Statement, invalid func(int, jsonx.Value) error) ([]int64, error) {
	adapter, ok := d.db.Driver().(batchDriver)
	if !ok || len(statements) == 0 {
		return RunStatements(ctx, d.db, statements)
	}
	bound := make([]Statement, len(statements))
	for i, s := range statements {
		bound[i] = statement(s.SQL, bindArgs(s.Args)...)
	}
	results, err := adapter.Batch(ctx, bound)
	if err != nil {
		return nil, err
	}
	changes := make([]int64, len(results))
	for i, v := range results {
		n, ok := jsonx.ReadSafeInteger(v)
		if !ok && invalid != nil {
			if err := invalid(i, v); err != nil {
				return nil, err
			}
		}
		changes[i] = n
	}
	return changes, nil
}

func omittedChanges(label string) error {
	return errorText("SQLite driver omitted meta.changes for " + label)
}

func (d *database) execCount(ctx context.Context, query string, args ...any) (int64, error) {
	return executeCount(ctx, d.db, statement(query, args...))
}

func (d *database) requireChanges(ctx context.Context, label, query string, args ...any) (int64, error) {
	n, err := d.execCount(ctx, query, args...)
	if err == ErrMissingChanges {
		return 0, omittedChanges(label)
	}
	return n, err
}

func (d *database) requireHit(ctx context.Context, label, query string, args ...any) (bool, error) {
	n, err := d.requireChanges(ctx, label, query, args...)
	return n > 0, err
}

// exec runs one statement and returns how many rows it has changed.
func (d *database) exec(ctx context.Context, query string, args ...any) (int64, error) {
	return execute(ctx, d.db, statement(query, args...))
}

func (d *database) execHit(ctx context.Context, query string, args ...any) (bool, error) {
	changes, err := d.exec(ctx, query, args...)
	return changes > 0, err
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func execute(ctx context.Context, target execer, s Statement) (int64, error) {
	n, err := executeCount(ctx, target, s)
	if err == ErrMissingChanges {
		return 0, nil
	}
	return n, err
}

func executeCount(ctx context.Context, target execer, s Statement) (int64, error) {
	result, err := target.ExecContext(ctx, s.SQL, bindArgs(s.Args)...)
	if err != nil {
		return 0, sqldb.AsError(err)
	}
	return result.RowsAffected()
}

// bindArgs gives parameters the storage classes of existing databases: every
// number is a REAL, which a column with INTEGER affinity converts back, and a
// lone surrogate becomes U+FFFD.
func bindArgs(args []any) []any {
	bound := make([]any, len(args))
	for i, arg := range args {
		switch arg := arg.(type) {
		case jsonx.Number:
			bound[i] = arg.Float64()
		case string:
			bound[i] = args[i]
			if normalized := jsonx.ToWellFormed(arg); normalized != arg {
				bound[i] = normalized
			}
		case *string:
			if arg != nil {
				bound[i] = jsonx.ToWellFormed(*arg)
			}
		case int:
			bound[i] = float64(arg)
		case int64:
			bound[i] = float64(arg)
		case *int64:
			if arg != nil {
				bound[i] = float64(*arg)
			}
		case *float64:
			if arg != nil {
				bound[i] = *arg
			}
		case bool:
			bound[i] = sqliteBoolean(arg)
		default:
			bound[i] = arg
		}
	}
	return bound
}

func sqliteBoolean(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

// scanFunc reads the columns of the current row.
type scanFunc func(columns ...any) error

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// A pairDriver starts both queries together and returns two ordered result sets.
type pairDriver interface {
	QueryPair(ctx context.Context, db *sql.DB, first, second string, args ...any) (*sql.Rows, error)
}

func queryPair[A, B any](ctx context.Context, q queryer, firstSQL string, readFirst func(scanFunc) (A, error),
	secondSQL string, readSecond func(scanFunc) (B, error), args ...any) ([]A, []B, error) {
	db, pool := q.(*sql.DB)
	if !pool {
		first, err := queryAllOn(ctx, q, readFirst, firstSQL, args...)
		if err != nil {
			return nil, nil, err
		}
		second, err := queryAllOn(ctx, q, readSecond, secondSQL, args...)
		return first, second, err
	}

	rows, err := db.Driver().(pairDriver).QueryPair(ctx, db, firstSQL, secondSQL, bindArgs(args)...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	first, err := readResultSet(rows, readFirst)
	if err != nil {
		return nil, nil, err
	}
	if !rows.NextResultSet() {
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
		return nil, nil, errors.New("SQL adapter omitted second result set")
	}
	second, err := readResultSet(rows, readSecond)
	return first, second, err
}

// queryAll returns what read makes of each row.
func queryAll[T any](ctx context.Context, d *database, read func(scan scanFunc) (T, error), query string, args ...any) ([]T, error) {
	return queryAllOn(ctx, d.db, read, query, args...)
}

func queryAllOn[T any](ctx context.Context, q queryer, read func(scan scanFunc) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, bindArgs(args)...)
	if err != nil {
		return nil, sqldb.AsError(err)
	}
	defer rows.Close()
	return readResultSet(rows, read)
}

func readResultSet[T any](rows *sql.Rows, read func(scanFunc) (T, error)) ([]T, error) {
	results := []T{}
	for rows.Next() {
		result, err := read(rows.Scan)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	if err := rows.Err(); err != nil {
		return nil, sqldb.AsError(err)
	}
	return results, nil
}

// first returns the first of the results, or the zero value if there is none.
func first[T any](results []T, err error) (T, error) {
	if err != nil || len(results) == 0 {
		var none T
		return none, err
	}
	return results[0], nil
}

// readColumn reads a row that has a single column.
func readColumn[T any](scan scanFunc) (T, error) {
	var value T
	err := scan(&value)
	return value, err
}

// jsonArray encodes a set of ids as the one parameter that json_each expands.
func jsonArray[T string | int64](values []T) string {
	array := jsonx.NewArray()
	for _, value := range values {
		switch value := any(value).(type) {
		case string:
			array.Append(value)
		case int64:
			array.Append(jsonx.Int(value))
		}
	}
	return encodeJSON(array)
}

// encodeJSON is JSON.stringify of a value without undefined at the top.
func encodeJSON(value jsonx.Value) string {
	data, err := jsonx.Encode(value)
	if err != nil {
		panic(err) // only values from outside the JSON model fail
	}
	return string(data)
}

// parseStoredJSON decodes a stored column. Only its syntax is checked.
func parseStoredJSON(raw, message string) (jsonx.Value, error) {
	value, err := zodx.ParseJSON(raw)
	if err != nil {
		return nil, jsonx.WithCause(errorText(message), err)
	}
	return value, nil
}

// errorText is an error without a particular class.
type errorText string

func (e errorText) Error() string { return string(e) }

// Optional is a field of a patch that is left alone unless Set.
type Optional[T any] struct {
	Value T
	Set   bool
}

// Some returns an Optional that is set.
func Some[T any](value T) Optional[T] { return Optional[T]{value, true} }

// uniqueValues returns values without repetitions, in order.
func uniqueValues[T comparable](values []T) []T {
	seen := make(map[T]bool, len(values))
	unique := make([]T, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	return unique
}

func parallel[T any](values []T, run func(T) error) error {
	var group sync.WaitGroup
	var once sync.Once
	var firstErr error
	for _, v := range values {
		group.Go(func() {
			if err := run(v); err != nil {
				once.Do(func() { firstErr = err })
			}
		})
	}
	group.Wait()
	return firstErr
}
