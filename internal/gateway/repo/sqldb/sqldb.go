// Package sqldb opens the gateway's SQLite database and reports its errors.
package sqldb

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"modernc.org/sqlite"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Open opens the database file at path, creating it and its missing parent
// directories. ":memory:" opens a private in-memory database.
//
// The pool holds exactly one connection, so foreign_keys stays on for every
// statement and a transaction owns the whole database. Finish reading or close
// a Rows, Conn or Tx before using the DB again, or that use waits forever.
// Double quotes delimit identifiers. The busy timeout is SQLite's default zero.
// Prepare and Query use the first statement. Exec runs the whole script.
// Unbound parameters are NULL. Invalid UTF-8 in TEXT reads as U+FFFD.
//
// Cells read as nil, int64, float64, string or []byte, following their storage
// class. An INTEGER beyond ±(2^53-1) fails the read with a RangeError. A float64
// argument binds as REAL and an int64 as INTEGER. RowsAffected counts only the
// rows a statement changed itself, not those changed by triggers and cascades.
func Open(path string) (*sql.DB, error) {
	path = jsonx.ToWellFormed(path)
	if path != ":memory:" {
		dir, _ := filepath.Split(strings.TrimRight(path, "/"))
		if dir == "" {
			dir = "."
		} else if len(dir) > 1 {
			dir = strings.TrimSuffix(dir, "/")
		}
		if strings.IndexByte(dir, 0) >= 0 {
			quoted := "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'", "\x00", "\\x00", "\n", "\\n", "\t", "\\t", "\r", "\\r").Replace(dir) + "'"
			if jsonx.UTF16Len(quoted) > 128 {
				quoted = jsonx.Slice(quoted, 0, 128) + "..."
			}
			return nil, errors.New("The argument 'path' must be a string, Uint8Array, or URL without null bytes. Received " + quoted)
		}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return nil, mkdirError(dir, err)
		}
	}
	if strings.IndexByte(path, 0) >= 0 {
		return nil, errors.New(`The "path" argument must be a string, Uint8Array, or URL without null bytes.`)
	}
	db := sql.OpenDB(connector(path))
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, AsError(err)
	}
	return db, nil
}

func mkdirError(dir string, err error) error {
	if errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.ENOTDIR) {
		if info, statErr := os.Stat(dir); statErr == nil && !info.IsDir() {
			return fmt.Errorf("EEXIST: file already exists, mkdir '%s'", dir)
		} else if statErr != nil {
			err = statErr
		}
	}
	switch {
	case errors.Is(err, syscall.ENAMETOOLONG):
		return fmt.Errorf("ENAMETOOLONG: name too long, mkdir '%s'", dir)
	case errors.Is(err, syscall.ENOTDIR):
		return fmt.Errorf("ENOTDIR: not a directory, mkdir '%s'", dir)
	case errors.Is(err, syscall.ENOENT):
		return fmt.Errorf("ENOENT: no such file or directory, mkdir '%s'", dir)
	case errors.Is(err, syscall.ELOOP):
		return fmt.Errorf("ELOOP: too many symbolic links encountered, mkdir '%s'", dir)
	}
	return err
}

// Error is an error reported by SQLite.
type Error struct {
	// Code is the extended result code.
	Code int
	// Message is SQLite's own message, such as "UNIQUE constraint failed: t.x".
	Message       string
	rolledBack    bool
	noTransaction bool
}

// RolledBack reports whether SQLite confirmed rollback after a failed commit.
func RolledBack(err error) bool {
	e, ok := err.(*Error)
	return ok && e.rolledBack
}

// RollbackBeforeCommit handles statements that abort the transaction themselves
// (e.g. RAISE(ROLLBACK)). Only use for DML before any attempt to commit.
func RollbackBeforeCommit(tx *sql.Tx) bool {
	err := tx.Rollback()
	e, ok := err.(*Error)
	return err == nil || (ok && e.noTransaction)
}

// IsFile reports whether db was opened with an ordinary filesystem path.
// SQLite URI filenames can also designate in-memory databases.
func IsFile(db *sql.DB) bool {
	path, ok := db.Driver().(connector)
	return ok && path != "" && path != ":memory:" && !strings.HasPrefix(string(path), "file:")
}

func (e *Error) Error() string { return e.Message }

// AsError converts an error from the driver to an *Error carrying the bare
// SQLite message. Any other error, including nil, is returned unchanged.
func AsError(err error) error {
	var driverError *sqlite.Error
	if !errors.As(err, &driverError) {
		return err
	}
	// The driver formats "<code description>: <message> (<code>)" and leaves the
	// message out when it equals the description. Descriptions contain no colon.
	code := driverError.Code()
	message := strings.TrimSuffix(driverError.Error(), " (SQLITE_BUSY)")
	message = strings.TrimSuffix(message, fmt.Sprintf(" (%d)", code))
	if _, detail, found := strings.Cut(message, ": "); found {
		message = detail
	}
	return &Error{Code: code, Message: message}
}
