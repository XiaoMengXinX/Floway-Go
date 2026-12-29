package server

import (
	"database/sql"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestSQLiteVectors(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prepared := map[string]*sql.Stmt{}
	defer func() {
		for _, stmt := range prepared {
			stmt.Close()
		}
	}()
	testvec.RunFile(t, "testdata/vectors/sqlite.json", testvec.Options{}, func(c *testvec.Case) {
		ctx := c.Context()
		bind := func(args []any) repo.BoundStatement {
			query := args[0].(string)
			stmt := prepared[query]
			if stmt == nil {
				var err error
				stmt, err = db.PrepareContext(ctx, query)
				if err != nil {
					c.Fatal(err)
				}
				prepared[query] = stmt
			}
			return repo.BoundStatement{Stmt: stmt, Args: args[1:]}
		}
		args := c.Args()
		var got any
		var err error
		switch c.Field("symbol") {
		case "exec":
			_, err = db.ExecContext(ctx, args[0].(string))
			got = jsonx.Undefined
		case "first":
			s := bind(args)
			row, e := sqldb.First(ctx, s.Stmt, s.Args...)
			err = e
			if row != nil {
				got = row
			}
		case "all":
			s := bind(args)
			got, err = sqldb.All(ctx, s.Stmt, s.Args...)
		case "run":
			var changes int64
			changes, err = bind(args).Run(ctx)
			got = sqliteRunResult(changes)
		case "batch":
			batches := make([][]repo.BoundStatement, len(args))
			for i, arg := range args {
				for _, item := range arg.(*jsonx.Array).All() {
					var s repo.BoundStatement
					if item != nil {
						s = bind(item.(*jsonx.Array).Items())
					}
					batches[i] = append(batches[i], s)
				}
			}
			results := make([]any, len(batches))
			errs := make([]error, len(batches))
			var wg sync.WaitGroup
			for i, batch := range batches {
				wg.Go(func() {
					changes, e := repo.RunPreparedBatch(ctx, db, batch)
					errs[i] = e
					rows := jsonx.NewArray()
					for _, n := range changes {
						rows.Append(sqliteRunResult(n))
					}
					results[i] = rows
				})
			}
			wg.Wait()
			for _, e := range errs {
				if e != nil {
					err = e
					break
				}
			}
			if len(results) == 1 {
				got = results[0]
			} else {
				got = jsonx.NewArray(results...)
			}
		default:
			c.Fatalf("unknown SQLite operation %v", c.Field("symbol"))
		}
		switch err.(type) {
		case *sqldb.Error:
			err = testvec.WithErrorFields(err, jsonx.M("code", "ERR_SQLITE_ERROR"))
		case *jsonx.RangeError:
			err = testvec.WithErrorFields(err, jsonx.M("code", "ERR_OUT_OF_RANGE"))
		}
		c.Check(got, err)
	})
}

func sqliteRunResult(changes int64) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("results", jsonx.NewArray()), jsonx.M("success", true), jsonx.M("meta", jsonx.NewObject(jsonx.M("changes", jsonx.Int(changes)))))
}
