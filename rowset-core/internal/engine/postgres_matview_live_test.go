package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// A materialized view is listed with its columns like a view, and its
// definition recreates a materialized view with its indexes, not a plain
// view. Functions an extension installed are left out of the routine list,
// as pgAdmin does: they belong to the extension, not to the schema's author.
func TestLivePostgresMaterializedViewsAndExtensionRoutines(t *testing.T) {
	password := os.Getenv("ROWSET_MATRIX_POSTGRES_PASSWORD")
	if password == "" {
		t.Skip("ROWSET_MATRIX_POSTGRES_PASSWORD is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	m := NewManager()
	defer m.Close()
	c := Connection{ID: "pg-matview", Engine: "postgres", Host: "127.0.0.1", Port: liveSQLPort(t, "postgres", 55432), Database: "rowset_e2e", Username: "postgres", Password: password}
	db, err := m.database(c)
	if err != nil {
		t.Fatal(err)
	}
	cleanup := func() {
		for _, statement := range []string{
			"DROP MATERIALIZED VIEW IF EXISTS public.mv_region_totals",
			"DROP TABLE IF EXISTS public.mv_orders",
			"DROP FUNCTION IF EXISTS public.mv_own_function()",
			"DROP EXTENSION IF EXISTS pgcrypto",
		} {
			_, _ = db.ExecContext(context.Background(), statement)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	for _, statement := range []string{
		"CREATE TABLE public.mv_orders (id int PRIMARY KEY, region text NOT NULL, total numeric(10,2))",
		"INSERT INTO public.mv_orders VALUES (1, 'eu', 10), (2, 'us', 20)",
		"CREATE MATERIALIZED VIEW public.mv_region_totals AS SELECT region, sum(total) AS total FROM public.mv_orders GROUP BY region",
		"CREATE UNIQUE INDEX mv_region_totals_region ON public.mv_region_totals (region)",
		"CREATE EXTENSION pgcrypto",
		"CREATE FUNCTION public.mv_own_function() RETURNS int LANGUAGE sql AS 'SELECT 1'",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	schema, err := m.Schema(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	columns := schema.Tables["public.mv_region_totals"]
	if len(columns) != 2 || columns[0].Name != "region" || columns[1].Name != "total" || columns[1].DataType != "numeric" {
		t.Fatalf("materialized view columns: %+v", columns)
	}
	if !schema.Views["public.mv_region_totals"] {
		t.Fatal("materialized view is not marked as a view")
	}
	own := false
	for _, routine := range schema.Routines {
		if routine.Name == "gen_random_bytes" || routine.Name == "crypt" {
			t.Fatalf("extension function %s listed as a routine", routine.Name)
		}
		own = own || routine.Name == "mv_own_function"
	}
	if !own {
		t.Fatal("the schema's own function is missing")
	}
	ddl, err := m.ObjectDDL(ctx, c, "view", "public", "mv_region_totals")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"CREATE MATERIALIZED VIEW", "WITH DATA", "CREATE UNIQUE INDEX mv_region_totals_region"} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("definition lacks %q:\n%s", want, ddl)
		}
	}
	if strings.Contains(ddl, "OR REPLACE") {
		t.Fatalf("a materialized view cannot be CREATE OR REPLACE:\n%s", ddl)
	}
	// The definition recreates the object it came from.
	if _, err := db.ExecContext(ctx, "DROP MATERIALIZED VIEW public.mv_region_totals"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatalf("definition does not run: %v\n%s", err, ddl)
	}
	var kind string
	if err := db.QueryRowContext(ctx, "SELECT relkind::text FROM pg_class WHERE oid = 'public.mv_region_totals'::regclass").Scan(&kind); err != nil || kind != "m" {
		t.Fatalf("recreated relkind=%q err=%v", kind, err)
	}
}
