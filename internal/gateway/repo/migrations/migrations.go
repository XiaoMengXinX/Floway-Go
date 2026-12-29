// Package migrations holds the gateway's schema migrations and applies them.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
)

// Files holds every gateway migration, named as recorded in the _migrations
// ledger. Released files are never edited, so any database keeps upgrading.
//
//go:embed *.sql
var Files embed.FS

// Apply runs, in UTF-16 code unit order of their names, the .sql files at the
// root of files that the _migrations ledger of db does not list. Each file and
// its ledger row commit in one transaction. The first failure rolls that file
// back and is returned without added context; earlier files stay applied. SQLite
// failures are returned as *sqldb.Error.
func Apply(ctx context.Context, db *sql.DB, files fs.FS) error {
	// Statements that open and close transactions must share a connection.
	conn, err := db.Conn(ctx)
	if err != nil {
		return sqldb.AsError(err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS _migrations (name TEXT PRIMARY KEY)"); err != nil {
		return sqldb.AsError(err)
	}
	applied, err := appliedNames(ctx, conn)
	if err != nil {
		return sqldb.AsError(err)
	}
	names, err := migrationNames(files)
	if err != nil {
		return err
	}
	for _, name := range names {
		if applied[name] {
			continue
		}
		script, err := fs.ReadFile(files, name)
		if err != nil {
			// File systems disagree on the error code for reading a directory.
			if info, statErr := fs.Stat(files, name); statErr == nil && info.IsDir() {
				return errors.New("EISDIR: illegal operation on a directory, read")
			}
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return fmt.Errorf("ENOENT: no such file or directory, open '%s'", filepath.Join(fmt.Sprint(files), name))
			case errors.Is(err, syscall.ELOOP):
				return fmt.Errorf("ELOOP: too many symbolic links encountered, open '%s'", filepath.Join(fmt.Sprint(files), name))
			}
			return err
		}
		if err := applyFile(ctx, conn, name, shared.DecodeUTF8Lossy(script)); err != nil {
			return sqldb.AsError(err)
		}
	}
	return nil
}

func appliedNames(ctx context.Context, conn *sql.Conn) (map[string]bool, error) {
	rows, err := conn.QueryContext(ctx, "SELECT name FROM _migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	applied := map[string]bool{}
	for rows.Next() {
		var name any
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if text, ok := name.(string); ok && columns[0] == "name" {
			applied[text] = true
		}
	}
	return applied, rows.Err()
}

func migrationNames(files fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		// os.DirFS reports "." in PathError and keeps the root in the FS.
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("ENOENT: no such file or directory, scandir '%s'", files)
		case errors.Is(err, syscall.ENOTDIR):
			return nil, fmt.Errorf("ENOTDIR: not a directory, scandir '%s'", files)
		}
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	slices.SortFunc(names, jsonx.Compare)
	return names, nil
}

func applyFile(ctx context.Context, conn *sql.Conn, name, script string) error {
	// A script may end the transaction itself, which sql.Tx cannot follow.
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	err := func() error {
		if _, err := conn.ExecContext(ctx, script); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO _migrations (name) VALUES (?)", name); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, "COMMIT")
		return err
	}()
	if err != nil {
		// The connection outlives ctx, so the rollback must run even when ctx is
		// done. Its own error only says that the script left no transaction open.
		conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
	}
	return err
}
