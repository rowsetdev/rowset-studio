//go:build cgo

package engine

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	duckdb "github.com/duckdb/duckdb-go/v2"
)

// CreateDuckDBDataset materializes the uploaded data so the regular DuckDB
// connection can use it after the upload file and the importing process are gone.
func CreateDuckDBDataset(ctx context.Context, database, source, extension string) (err error) {
	var reader string
	switch extension {
	case ".csv":
		reader = "read_csv_auto"
	case ".json", ".ndjson", ".jsonl":
		reader = "read_json_auto"
	case ".parquet":
		reader = "read_parquet"
	default:
		return errors.New("unsupported dataset format")
	}
	db, err := openDuckDB(database)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	_, err = db.ExecContext(ctx, "CREATE TABLE data AS SELECT * FROM "+reader+"(?)", source)
	return err
}

// WriteDuckDBParquet writes the governed result to an isolated staging
// database, preserving the native values for untransformed columns.
func WriteDuckDBParquet(ctx context.Context, path string, stream *RowStream, transforms map[int]func(any) any, limit int) (count int64, truncated bool, err error) {
	db, err := openDuckDB(filepath.Join(filepath.Dir(path), "export.duckdb"))
	if err != nil {
		return 0, false, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, false, err
	}
	defer conn.Close()
	names, kinds := stream.Columns(), stream.DatabaseTypes()
	fields := make([]string, len(names))
	used := make(map[string]bool, len(names))
	for i, name := range names {
		unique := name
		for suffix := 2; used[strings.ToLower(unique)]; suffix++ {
			unique = fmt.Sprintf("%s_%d", name, suffix)
		}
		used[strings.ToLower(unique)] = true
		kind := kinds[i]
		if transforms[i] != nil || kind == "ENUM" || kind == "SQLNULL" {
			kind = "VARCHAR"
		}
		if kind == "" {
			return 0, false, fmt.Errorf("unsupported Parquet column type for %q", name)
		}
		fields[i] = QuoteIdentifier("duckdb", unique) + " " + kind
	}
	if _, err := conn.ExecContext(ctx, "CREATE TABLE result ("+strings.Join(fields, ", ")+")"); err != nil {
		return 0, false, err
	}
	err = conn.Raw(func(raw any) (appendErr error) {
		appender, err := duckdb.NewAppenderFromConn(raw.(driver.Conn), "", "result")
		if err != nil {
			return err
		}
		defer func() { appendErr = errors.Join(appendErr, appender.Close()) }()
		values := make([]driver.Value, len(fields))
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			row, more, err := stream.NextRaw()
			if err != nil || !more {
				return err
			}
			if limit > 0 && count >= int64(limit) {
				truncated = true
				return nil
			}
			for i, value := range row {
				if transform := transforms[i]; transform != nil && value != nil {
					normalized := []any{value}
					normalizeValues(normalized, kinds[i:i+1])
					value = transform(normalized[0])
					if value != nil {
						value = fmt.Sprint(value)
					}
				}
				values[i] = value
			}
			if err := appender.AppendRow(values...); err != nil {
				return err
			}
			count++
		}
	})
	if err != nil {
		return count, truncated, err
	}
	_, err = conn.ExecContext(ctx, "COPY result TO "+literal(path)+" (FORMAT PARQUET)")
	return count, truncated, err
}
