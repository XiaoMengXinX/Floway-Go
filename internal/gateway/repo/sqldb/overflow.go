package sqldb

import (
	"database/sql/driver"
	"errors"
	"unsafe"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// modernc's translated C callbacks take a Go function value as a uintptr.
// Only package-level functions have static lifetime.
func callback[T any](fn T) uintptr {
	return *(*uintptr)(unsafe.Pointer(&fn))
}

const pointerSize = unsafe.Sizeof(uintptr(0))

// SQLite's last physical slot carries a private array of sqlite3_value
// pointers. This preserves storage classes, embedded NULs, and partial binds.
func (c *conn) registerOverflow() error {
	name, err := libc.CString(overflowFunction)
	if err != nil {
		return err
	}
	rc := sqlite3.Xsqlite3_create_function(c.tls, c.db, name, 2,
		sqlite3.SQLITE_UTF8|sqlite3.SQLITE_DETERMINISTIC|sqlite3.SQLITE_DIRECTONLY,
		name, callback(overflowValue), 0, 0)
	if rc != sqlite3.SQLITE_OK {
		libc.Xfree(c.tls, name)
		return c.failure(rc)
	}
	c.parameterType = name
	return nil
}

func overflowValue(tls *libc.TLS, ctx uintptr, argc int32, argv uintptr) {
	tag := sqlite3.Xsqlite3_user_data(tls, ctx)
	values := sqlite3.Xsqlite3_value_pointer(tls, libc.AtomicLoadPUintptr(argv), tag)
	if values == 0 {
		return
	}
	i := uintptr(sqlite3.Xsqlite3_value_int64(tls, libc.AtomicLoadPUintptr(argv+pointerSize)))
	if i < libc.AtomicLoadPUintptr(values) {
		if v := libc.AtomicLoadPUintptr(values + (i+1)*pointerSize); v != 0 {
			sqlite3.Xsqlite3_result_value(tls, ctx, v)
		}
	}
}

func freeOverflow(tls *libc.TLS, values uintptr) {
	for i := range libc.AtomicLoadPUintptr(values) {
		sqlite3.Xsqlite3_value_free(tls, libc.AtomicLoadPUintptr(values+(i+1)*pointerSize))
	}
	sqlite3.Xsqlite3_free(tls, values)
}

func (s *stmt) bindOverflow(args map[int32]driver.Value) error {
	n := uintptr(len(s.sparse.slots) - overflowSlot + 1)
	size := (n + 1) * pointerSize
	values := sqlite3.Xsqlite3_malloc64(s.tls, uint64(size))
	if values == 0 {
		return errors.New("out of memory")
	}
	clear(libc.GoBytes(values, int(size)))
	libc.AtomicStorePUintptr(values, n)
	rc := sqlite3.Xsqlite3_bind_pointer(s.tls, s.handle, overflowSlot, values, s.parameterType, callback(freeOverflow))
	if rc != sqlite3.SQLITE_OK {
		return s.failure(rc)
	}

	sql, err := libc.CString("SELECT ?")
	if err != nil {
		return err
	}
	defer libc.Xfree(s.tls, sql)
	tmp, _, err := s.compile(sql)
	if err != nil {
		return err
	}
	defer tmp.Close()
	for slot, arg := range args {
		if err := tmp.bindValue(1, arg); err != nil {
			return err
		}
		if rc := sqlite3.Xsqlite3_step(s.tls, tmp.handle); rc != sqlite3.SQLITE_ROW {
			return s.failure(rc)
		}
		v := sqlite3.Xsqlite3_value_dup(s.tls, sqlite3.Xsqlite3_column_value(s.tls, tmp.handle, 0))
		if v == 0 {
			return errors.New("out of memory")
		}
		libc.AtomicStorePUintptr(values+uintptr(slot-overflowSlot+1)*pointerSize, v)
		if err := tmp.reset(); err != nil {
			return err
		}
	}
	return nil
}
