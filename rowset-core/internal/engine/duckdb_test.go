//go:build cgo

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDuckDBQuerySchemaDDLAndPrecision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "analytics.duckdb")
	db, err := openDuckDB(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE items(id BIGINT, amount DECIMAL(38,6), name VARCHAR); INSERT INTO items VALUES (9007199254740993,12345678901234567890.123456,'hello'); CREATE VIEW names AS SELECT name FROM items`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager()
	defer m.Close()
	c := Connection{ID: "duckdb", Engine: "duckdb", Database: path}
	ctx := context.Background()
	if err = m.Test(ctx, c); err != nil {
		t.Fatal(err)
	}
	schema, err := m.Schema(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(schema.Tables["main.items"]) != 3 || !schema.Views["main.names"] {
		t.Fatalf("schema: %#v", schema)
	}
	ddl, err := m.ObjectDDL(ctx, c, "table", "main", "items")
	if err != nil || !strings.Contains(ddl, "DECIMAL(38,6)") && !strings.Contains(ddl, "DECIMAL(38, 6)") {
		t.Fatalf("ddl: %s %v", ddl, err)
	}
	r, err := m.Execute(ctx, c, "SELECT id,amount,name FROM items", 10)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows[0][0] != int64(9007199254740993) || r.Rows[0][1] != "12345678901234567890.123456" {
		t.Fatalf("precision: %#v", r.Rows)
	}
}

func TestDuckDBReachesOnlyItsOwnFolder(t *testing.T) {
	folder, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "nearby.csv"), []byte("x\n1\n2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "rowset-community.env")
	if err := os.WriteFile(secret, []byte("ROWSET_JWT_SECRET=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := openDuckDB(filepath.Join(folder, "local.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	quote := func(path string) string { return "'" + strings.ReplaceAll(path, "'", "''") + "'" }
	var count int
	if err := db.QueryRow("SELECT count(*) FROM read_csv_auto(" + quote(filepath.Join(folder, "nearby.csv")) + ")").Scan(&count); err != nil || count != 2 {
		t.Fatalf("a file next to the database must stay readable: %d %v", count, err)
	}
	if _, err := db.Exec("COPY (SELECT 1 AS x) TO " + quote(filepath.Join(folder, "out.csv"))); err != nil {
		t.Fatalf("COPY next to the database: %v", err)
	}
	for _, statement := range []string{
		"SELECT * FROM read_text(" + quote(secret) + ")",
		"ATTACH " + quote(filepath.Join(outside, "other.duckdb")),
		"COPY (SELECT 1) TO " + quote(filepath.Join(outside, "out.csv")),
		"SET enable_external_access=true",
		"SET lock_configuration=false",
		"SET allowed_directories=[" + quote(outside+string(filepath.Separator)) + "]",
	} {
		if _, err := db.Exec(statement); err == nil {
			t.Errorf("%s: want refused", statement)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "out.csv")); err == nil {
		t.Fatal("COPY wrote outside the database folder")
	}
}

// Two saved connections can point at the same DuckDB file; DuckDB shares the
// instance between them, so the second open finds the sandbox already locked.
func TestDuckDBSecondConnectionToTheSameFile(t *testing.T) {
	folder, outside := t.TempDir(), t.TempDir()
	path := filepath.Join(folder, "shared.duckdb")
	first, err := openDuckDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := first.Exec("CREATE TABLE t AS SELECT 1 AS id"); err != nil {
		t.Fatal(err)
	}
	second, err := openDuckDB(path)
	if err != nil {
		t.Fatalf("second connection to the same file: %v", err)
	}
	defer second.Close()
	var count int
	if err := second.QueryRow("SELECT count(*) FROM t").Scan(&count); err != nil || count != 1 {
		t.Fatalf("second connection reads: %d %v", count, err)
	}
	if _, err := second.Exec("COPY (SELECT 1) TO '" + filepath.Join(outside, "out.csv") + "'"); err == nil {
		t.Fatal("the second connection escaped the sandbox")
	}
}

// SUMMARIZE, PIVOT and FROM-first are reads: run as commands, their rows were
// thrown away and the result read "0 rows".
func TestDuckDBShortReadsReturnRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "short.duckdb")
	db, err := openDuckDB(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE sales AS SELECT * FROM (VALUES ('a', 2025, 1), ('a', 2026, 2), ('b', 2026, 3)) v(city, year, amount)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager()
	defer m.Close()
	c := Connection{ID: "short", Engine: "duckdb", Database: path}
	for query, want := range map[string]int{
		"SUMMARIZE sales":                                   3,
		"SUMMARIZE SELECT city FROM sales":                  1,
		"SELECT * FROM (SUMMARIZE sales)":                   3,
		"FROM sales LIMIT 1":                                1,
		"FROM sales SELECT city WHERE year = 2026":          2,
		"(FROM sales)":                                      3,
		"WITH x AS (FROM sales) FROM x":                     3,
		"PIVOT sales ON year USING sum(amount)":             2,
		"UNPIVOT sales ON year, amount INTO NAME n VALUE v": 6,
	} {
		result, err := m.Execute(context.Background(), c, query, 100)
		if err != nil || len(result.Rows) != want {
			t.Errorf("%s: %d rows, want %d (%v)", query, len(result.Rows), want, err)
		}
		stream, err := m.Query(context.Background(), c, query)
		if err != nil {
			t.Errorf("%s: stream: %v", query, err)
			continue
		}
		stream.Close()
	}
}
