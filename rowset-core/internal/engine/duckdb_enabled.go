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
	// DuckDB shares one database instance per file within the process, so a
	// second connection to the same file finds the sandbox already set and
	// locked. It is the same file, hence the same folder: keep it as it is.
	var locked, external string
	if err := db.QueryRowContext(context.Background(), "SELECT current_setting('lock_configuration')::VARCHAR, current_setting('enable_external_access')::VARCHAR").Scan(&locked, &external); err == nil && locked == "true" {
		if external != "false" {
			return nil, errors.Join(errors.New("the DuckDB file is open with external access enabled"), db.Close())
		}
		return db, nil
	}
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
