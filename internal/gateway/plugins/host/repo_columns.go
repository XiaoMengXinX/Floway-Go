package host

import (
	"context"
	"database/sql"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

// SqlDatabase returns named fields in arbitrary order. Prepare the store's
// statement against an empty schema to recover SQLite's positional Scan order.
// Only JS-constructed adapters need this schema. No adapter SQL is executed here.
var repositorySchema = sync.OnceValues(func() (*sql.DB, error) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		return nil, err
	}
	if err = migrations.Apply(context.Background(), db, migrations.Files); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
})

func repositoryColumns(ctx context.Context, query string) ([]string, error) {
	db, err := repositorySchema()
	if err != nil {
		return nil, err
	}
	return sqldb.ColumnNames(ctx, db, query)
}
