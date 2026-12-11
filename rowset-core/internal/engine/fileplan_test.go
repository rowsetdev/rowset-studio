//go:build cgo

package engine

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// seed creates the database file itself: a connection to one that does not
// exist is refused, so a plan cannot be asked for before it is there.
func seed(t *testing.T, driver, path, statement string) {
	t.Helper()
	db, err := sql.Open(driver, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(statement); err != nil {
		t.Fatal(err)
	}
}

// A plan is read from the column that holds it. SQLite answers EXPLAIN QUERY
// PLAN with id, parent, notused, detail and DuckDB answers EXPLAIN with
// explain_key, explain_value, so taking the first column returned row
// numbers and the word "physical_plan" instead of the plan itself.
func TestFileEnginesReadTheirOwnPlans(t *testing.T) {
	dir := t.TempDir()
	m := NewManager()
	defer m.Close()
	ctx := context.Background()

	sqlitePath := filepath.Join(dir, "shop.sqlite3")
	sqlite := Connection{ID: "sqlite", Engine: "sqlite", Database: sqlitePath}
	seed(t, "sqlite", sqlitePath, "CREATE TABLE orders(id INTEGER PRIMARY KEY, total REAL); INSERT INTO orders VALUES (1, 250.0)")
	plan, format, err := m.Explain(ctx, sqlite, "SELECT * FROM orders WHERE total > 100", false)
	if err != nil {
		t.Fatal(err)
	}
	if format != PlanText || !strings.Contains(plan, "orders") {
		t.Fatalf("sqlite plan %q (%s)", plan, format)
	}
	if strings.ContainsAny(strings.TrimSpace(plan), "0123456789") && !strings.Contains(plan, "orders") {
		t.Fatalf("sqlite plan looks like row numbers: %q", plan)
	}
	// SQLite has no way to report an actual plan, and says so.
	if _, _, err := m.Explain(ctx, sqlite, "SELECT * FROM orders", true); !errors.Is(err, ErrActualPlanUnsupported) {
		t.Fatalf("sqlite actual plan: %v", err)
	}
	if caps := EngineCapabilities("sqlite"); !caps.Explain || caps.ExplainAnalyze || !caps.SQLExport {
		t.Fatalf("sqlite capabilities: %#v", caps)
	}

	duckPath := filepath.Join(dir, "shop.duckdb")
	duck := Connection{ID: "duckdb", Engine: "duckdb", Database: duckPath}
	seed(t, "duckdb", duckPath, "CREATE TABLE orders(id BIGINT, total DOUBLE); INSERT INTO orders VALUES (1, 250.0)")
	for _, analyze := range []bool{false, true} {
		plan, format, err := m.Explain(ctx, duck, "SELECT * FROM orders WHERE total > 100", analyze)
		if err != nil {
			t.Fatalf("duckdb analyze=%v: %v", analyze, err)
		}
		if format != PlanText || strings.Contains(plan, "physical_plan") || !strings.Contains(plan, "orders") {
			t.Fatalf("duckdb analyze=%v plan %q (%s)", analyze, plan, format)
		}
	}
	if caps := EngineCapabilities("duckdb"); !caps.Explain || !caps.ExplainAnalyze || !caps.SQLExport {
		t.Fatalf("duckdb capabilities: %#v", caps)
	}
}
