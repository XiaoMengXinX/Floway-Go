package sqldb

import (
	"context"
	"database/sql"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// First returns the first row as a JavaScript record, or nil for no rows.
// Later columns with the same name overwrite earlier values.
func First(ctx context.Context, statement *sql.Stmt, args ...any) (*jsonx.Object, error) {
	records, err := readRecords(ctx, statement, args, true)
	if err != nil || records.Len() == 0 {
		return nil, err
	}
	return records.At(0).(*jsonx.Object), nil
}

// All returns the results, success and meta properties of a statement read.
func All(ctx context.Context, statement *sql.Stmt, args ...any) (*jsonx.Object, error) {
	records, err := readRecords(ctx, statement, args, false)
	if err != nil {
		return nil, err
	}
	return jsonx.NewObject(jsonx.M("results", records), jsonx.M("success", true), jsonx.M("meta", jsonx.NewObject())), nil
}

func readRecords(ctx context.Context, statement *sql.Stmt, args []any, first bool) (*jsonx.Array, error) {
	bound := make([]any, len(args))
	for i, arg := range args {
		switch v := arg.(type) {
		case jsonx.Number:
			bound[i] = v.Float64()
		case int:
			bound[i] = float64(v)
		case int64:
			bound[i] = float64(v)
		default:
			bound[i] = v
		}
	}
	rows, err := statement.QueryContext(ctx, bound...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values, dest := make([]any, len(names)), make([]any, len(names))
	for i := range values {
		dest[i] = &values[i]
	}
	records := jsonx.NewArray()
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		record := jsonx.NewObject()
		for i, name := range names {
			switch v := values[i].(type) {
			case int64:
				record.Set(name, jsonx.Int(v))
			case float64:
				record.Set(name, jsonx.Float(v))
			default:
				record.Set(name, v)
			}
		}
		records.Append(record)
		if first {
			return records, rows.Close()
		}
	}
	return records, rows.Err()
}
