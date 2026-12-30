package sqldb

import (
	"context"
	"database/sql/driver"
	"fmt"
	"time"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var errEmptyStatement = &jsonx.TypeError{Message: "The SQL query contains no statements.", Code: "ERR_INVALID_ARG_VALUE"}

type stmt struct {
	*conn
	handle  uintptr
	sparse  *sparseParameters
	columns []string
}

func (s *stmt) Close() error {
	sqlite3.Xsqlite3_finalize(s.tls, s.handle)
	return nil
}

// SQLite permits partial binding. Unbound slots remain NULL.
func (s *stmt) NumInput() int { return -1 }

func (s *stmt) bind(args []driver.NamedValue) error {
	sqlite3.Xsqlite3_clear_bindings(s.tls, s.handle)
	return s.bindFresh(args)
}

// Direct Exec uses a freshly compiled statement or one cleared on release.
func (s *stmt) bindFresh(args []driver.NamedValue) error {
	count := int(sqlite3.Xsqlite3_bind_parameter_count(s.tls, s.handle))
	if s.sparse != nil {
		count = s.sparse.count
	}
	var pos int
	var overflow map[int32]driver.Value
	for _, arg := range args {
		// Positional arguments skip named slots. SQLite also names numbered
		// slots (including ?01), which still take positional values.
		index := pos + 1
		if arg.Name != "" {
			index = 1
		}
		for ; index <= count; index++ {
			var name string
			if s.sparse != nil {
				name = s.sparse.names[index]
			} else {
				name = libc.GoString(sqlite3.Xsqlite3_bind_parameter_name(s.tls, s.handle, int32(index)))
			}
			if arg.Name == "" {
				if name == "" || name[0] == '?' {
					pos = index
					break
				}
			} else if name != "" && name[1:] == arg.Name {
				break
			}
		}
		if index > count {
			return &Error{Code: sqlite3.SQLITE_RANGE, Message: "column index out of range"}
		}
		slot := int32(index)
		if s.sparse != nil {
			slot = s.sparse.slots[index]
			if slot == 0 {
				continue
			}
			if slot >= overflowSlot {
				if overflow == nil {
					overflow = make(map[int32]driver.Value)
				}
				overflow[slot] = arg.Value
				continue
			}
		}
		if err := s.bindValue(slot, arg.Value); err != nil {
			return err
		}
	}
	if len(overflow) > 0 {
		return s.bindOverflow(overflow)
	}
	return nil
}

func (s *stmt) bindValue(index int32, value driver.Value) error {
	var rc int32
	switch v := value.(type) {
	case nil:
		rc = sqlite3.Xsqlite3_bind_null(s.tls, s.handle, index)
	case int64:
		rc = sqlite3.Xsqlite3_bind_int64(s.tls, s.handle, index, v)
	case bool:
		rc = sqlite3.Xsqlite3_bind_int64(s.tls, s.handle, index, int64(libc.BoolInt32(v)))
	case float64:
		rc = sqlite3.Xsqlite3_bind_double(s.tls, s.handle, index, v)
	case time.Time:
		return s.bindValue(index, v.String())
	case string, []byte:
		str, ok := v.(string)
		if ok {
			str = jsonx.ToWellFormed(str)
		} else {
			str = string(v.([]byte))
		}
		p, err := libc.CString(str)
		if err != nil {
			return err
		}
		defer libc.Xfree(s.tls, p)
		// SQLITE_TRANSIENT asks SQLite to copy the bytes before returning.
		const transient = ^uintptr(0)
		if ok {
			rc = sqlite3.Xsqlite3_bind_text64(s.tls, s.handle, index, p, uint64(len(str)), transient, sqlite3.SQLITE_UTF8)
		} else {
			rc = sqlite3.Xsqlite3_bind_blob64(s.tls, s.handle, index, p, uint64(len(str)), transient)
		}
	default:
		return fmt.Errorf("unsupported SQLite value %T", v)
	}
	if rc != sqlite3.SQLITE_OK {
		return s.failure(rc)
	}
	return nil
}

func (s *stmt) step(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	rc := sqlite3.Xsqlite3_step(s.tls, s.handle)
	switch rc {
	case sqlite3.SQLITE_ROW:
		return true, nil
	case sqlite3.SQLITE_DONE:
		return false, nil
	case sqlite3.SQLITE_INTERRUPT:
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	return false, s.failure(rc)
}

func (s *stmt) runToCompletion(ctx context.Context) error {
	for {
		more, err := s.step(ctx)
		if !more {
			return err
		}
	}
}

// Reset finishes a write stopped at its first RETURNING row. Deferred
// constraints can still fail here, after sqlite3_step returned SQLITE_ROW.
func (s *stmt) reset() error {
	if rc := sqlite3.Xsqlite3_reset(s.tls, s.handle); rc != sqlite3.SQLITE_OK {
		return s.failure(rc)
	}
	return nil
}

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	defer s.interruptOnCancel(ctx)()
	if err := s.bind(args); err != nil {
		return nil, err
	}
	_, err := s.step(ctx)
	resetErr := s.reset()
	if err != nil {
		return nil, err
	}
	if resetErr != nil {
		return nil, resetErr
	}
	return s.result(), nil
}

func positional(args []driver.Value) []driver.NamedValue {
	values := make([]driver.NamedValue, len(args))
	for i, v := range args {
		values[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return values
}

func (s *stmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), positional(args))
}

func (s *stmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), positional(args))
}
