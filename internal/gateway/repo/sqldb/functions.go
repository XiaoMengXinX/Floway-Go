package sqldb

import (
	"fmt"
	"math"
	"slices"
	"sync"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

var unavailableFunctions = [...]string{"soundex", "sqlite_offset"}

var percentiles = [...]struct {
	name  string
	arity int32
	scale float64
}{
	{"median", 1, 1},
	{"percentile", 2, 100},
	{"percentile_cont", 2, 1},
	{"percentile_disc", 2, 1},
}

func (c *conn) registerFunctions() error {
	for _, fn := range unavailableFunctions {
		name, err := libc.CString(fn)
		if err != nil {
			return err
		}
		rc := sqlite3.Xsqlite3_create_function(c.tls, c.db, name, 1, sqlite3.SQLITE_UTF8, 0, 0, 0, 0)
		libc.Xfree(c.tls, name)
		if rc != sqlite3.SQLITE_OK {
			return c.failure(rc)
		}
	}
	for i, fn := range percentiles {
		name, err := libc.CString(fn.name)
		if err != nil {
			return err
		}
		rc := sqlite3.Xsqlite3_create_window_function(c.tls, c.db, name, fn.arity,
			sqlite3.SQLITE_UTF8|sqlite3.SQLITE_INNOCUOUS|sqlite3.SQLITE_DETERMINISTIC, uintptr(i),
			callback(percentileStep), callback(percentileFinal), callback(percentileValue), callback(percentileInverse), 0)
		libc.Xfree(c.tls, name)
		if rc != sqlite3.SQLITE_OK {
			return c.failure(rc)
		}
	}
	return nil
}

type percentileState struct {
	fraction float64
	values   []float64
	sorted   bool
}

// SQLite owns a distinct aggregate context per group and calls xFinal even
// when the statement is reset before the last row.
var aggregates sync.Map

func percentileError(tls *libc.TLS, ctx uintptr, message string) {
	p, err := libc.CString(message)
	if err != nil {
		sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
		return
	}
	defer libc.Xfree(tls, p)
	sqlite3.Xsqlite3_result_error(tls, ctx, p, -1)
}

func percentileStep(tls *libc.TLS, ctx uintptr, argc int32, argv uintptr) {
	fn := percentiles[sqlite3.Xsqlite3_user_data(tls, ctx)]
	fraction := 0.5
	if argc == 2 {
		p := libc.AtomicLoadPUintptr(argv + pointerSize)
		kind := sqlite3.Xsqlite3_value_numeric_type(tls, p)
		fraction = sqlite3.Xsqlite3_value_double(tls, p) / fn.scale
		if kind != sqlite3.SQLITE_INTEGER && kind != sqlite3.SQLITE_FLOAT || fraction < 0 || fraction > 1 {
			percentileError(tls, ctx, fmt.Sprintf("the fraction argument to %s() is not between 0.0 and %.1f", fn.name, fn.scale))
			return
		}
	}
	key := sqlite3.Xsqlite3_aggregate_context(tls, ctx, 1)
	if key == 0 {
		sqlite3.Xsqlite3_result_error_nomem(tls, ctx)
		return
	}
	current, ok := aggregates.Load(key)
	if !ok {
		current = &percentileState{fraction: fraction}
		aggregates.Store(key, current)
	}
	state := current.(*percentileState)
	if math.Abs(state.fraction-fraction) >= 0.001 {
		percentileError(tls, ctx, "the fraction argument to "+fn.name+"() is not the same for all input rows")
		return
	}
	y := libc.AtomicLoadPUintptr(argv)
	switch sqlite3.Xsqlite3_value_numeric_type(tls, y) {
	case sqlite3.SQLITE_NULL:
		return
	case sqlite3.SQLITE_INTEGER, sqlite3.SQLITE_FLOAT:
	default:
		percentileError(tls, ctx, "input to "+fn.name+"() is not numeric")
		return
	}
	v := sqlite3.Xsqlite3_value_double(tls, y)
	if math.IsInf(v, 0) {
		percentileError(tls, ctx, "Inf input to "+fn.name+"()")
		return
	}
	if state.sorted {
		i, _ := slices.BinarySearch(state.values, v)
		state.values = slices.Insert(state.values, i, v)
	} else {
		state.values = append(state.values, v)
	}
}

func percentileInverse(tls *libc.TLS, ctx uintptr, argc int32, argv uintptr) {
	y := libc.AtomicLoadPUintptr(argv)
	if sqlite3.Xsqlite3_value_type(tls, y) == sqlite3.SQLITE_NULL {
		return
	}
	current, _ := aggregates.Load(sqlite3.Xsqlite3_aggregate_context(tls, ctx, 0))
	state := current.(*percentileState)
	state.sort()
	i, _ := slices.BinarySearch(state.values, sqlite3.Xsqlite3_value_double(tls, y))
	state.values = slices.Delete(state.values, i, i+1)
}

func (s *percentileState) sort() {
	if !s.sorted {
		slices.Sort(s.values)
		s.sorted = true
	}
}

func percentileValue(tls *libc.TLS, ctx uintptr) {
	current, ok := aggregates.Load(sqlite3.Xsqlite3_aggregate_context(tls, ctx, 0))
	if !ok {
		return
	}
	state := current.(*percentileState)
	if len(state.values) == 0 {
		return
	}
	state.sort()
	rank := state.fraction * float64(len(state.values)-1)
	i := int(rank)
	v := state.values[i]
	if i+1 < len(state.values) && percentiles[sqlite3.Xsqlite3_user_data(tls, ctx)].name != "percentile_disc" {
		v += (rank - float64(i)) * (state.values[i+1] - v)
	}
	sqlite3.Xsqlite3_result_double(tls, ctx, v)
}

func percentileFinal(tls *libc.TLS, ctx uintptr) {
	percentileValue(tls, ctx)
	aggregates.Delete(sqlite3.Xsqlite3_aggregate_context(tls, ctx, 0))
}
