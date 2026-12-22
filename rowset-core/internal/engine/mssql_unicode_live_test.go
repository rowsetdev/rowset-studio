package engine

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Object names outside the server's code page: the definition lookups used
// '…' literals, which SQL Server reads as varchar and turns into "?".
func TestLiveMSSQLDefinitionsOfUnicodeNames(t *testing.T) {
	password := os.Getenv("ROWSET_MATRIX_MSSQL_PASSWORD")
	if password == "" {
		t.Skip("ROWSET_MATRIX_MSSQL_PASSWORD is not configured")
	}
	port := 51433
	if raw := os.Getenv("ROWSET_MATRIX_MSSQL_PORT"); raw != "" {
		var err error
		if port, err = strconv.Atoi(raw); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	m := NewManager()
	defer m.Close()
	c := Connection{ID: "mssql-unicode-ddl", Engine: "mssql", Host: "127.0.0.1", Port: port, Database: "rowset_e2e", Username: "sa", Password: password}
	db, err := m.database(c)
	if err != nil {
		t.Fatal(err)
	}
	table, view, sequence := "müşteri_表", "görünüm_表", "sıra_表"
	cleanup := func() {
		for _, statement := range []string{
			"DROP VIEW IF EXISTS dbo.[" + view + "]",
			"DROP TABLE IF EXISTS dbo.[" + table + "]",
			"DROP SEQUENCE IF EXISTS dbo.[" + sequence + "]",
		} {
			_, _ = db.ExecContext(context.Background(), statement)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	for _, statement := range []string{
		"CREATE TABLE dbo.[" + table + "] (id int PRIMARY KEY, [adı] nvarchar(20))",
		"CREATE VIEW dbo.[" + view + "] AS SELECT id FROM dbo.[" + table + "]",
		"CREATE SEQUENCE dbo.[" + sequence + "] AS int START WITH 1",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	for _, object := range []struct{ kind, name, want string }{
		{"table", table, "[adı]"},
		{"view", view, "CREATE VIEW"},
		{"sequence", sequence, "CREATE SEQUENCE"},
	} {
		ddl, err := m.ObjectDDL(ctx, c, object.kind, "dbo", object.name)
		if err != nil || !strings.Contains(ddl, object.want) {
			t.Errorf("%s %s: %v\n%s", object.kind, object.name, err, ddl)
		}
	}
}
