//go:build cgo

package engine

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	_ "github.com/duckdb/duckdb-go/v2"
)

const DuckDBAvailable = true

// openDuckDB opens a DuckDB file that can reach only its own folder: file
// functions, COPY, ATTACH and extension installs elsewhere are refused, and
// the configuration is locked so a query cannot lift the limit. Without it a
// DuckDB connection could read any file the Core process can, its own
// rowset.env with the token secret and encryption key included.
func openDuckDB(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	folder := filepath.Dir(absolute)
	if resolved, err := filepath.EvalSymlinks(folder); err == nil {
		folder = resolved
	}
	db, err := sql.Open("duckdb", absolute)
	if err != nil {
		return nil, err
	}
	allowed := strings.ReplaceAll(folder+string(filepath.Separator), "'", "''")
	for _, statement := range []string{
		"SET allowed_directories=['" + allowed + "']",
		"SET enable_external_access=false",
		"SET lock_configuration=true",
	} {
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			return nil, errors.Join(err, db.Close())
		}
	}
	return db, nil
}
