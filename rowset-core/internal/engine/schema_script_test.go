package engine

import (
	"database/sql"
	"strings"
	"testing"
)

func TestSchemaScriptDialectsAndValidation(t *testing.T) {
	for _, name := range []string{"postgres", "mysql", "mariadb", "mssql", "cockroachdb", "sqlite", "duckdb"} {
		t.Run(name, func(t *testing.T) {
			in := SchemaScriptInput{Operation: "create-table", Schema: "sales", Table: "a'\"`; DROP TABLE x;--", Columns: []SchemaColumn{{Name: "id", Type: "INTEGER", Primary: true}, {Name: "display name", Type: "VARCHAR(120)", Nullable: true, Default: "'Ayşe''s'"}}}
			query, err := SchemaScript(name, in)
			if err != nil || !strings.Contains(query, QuoteIdentifier(name, in.Table)) || !strings.Contains(query, "PRIMARY KEY") {
				t.Fatal(query, err)
			}
			in = SchemaScriptInput{Operation: "rename-column", Schema: "sales", Table: "orders", Name: "old", NewName: "new' name"}
			query, err = SchemaScript(name, in)
			if err != nil {
				t.Fatal(err)
			}
			if name == "mssql" {
				if query != "EXEC sp_rename N'[sales].[orders].[old]', N'new'' name', N'COLUMN';" {
					t.Fatal(query)
				}
			} else if !strings.Contains(query, "RENAME COLUMN "+QuoteIdentifier(name, "old")+" TO "+QuoteIdentifier(name, in.NewName)) {
				t.Fatal(query)
			}
			for _, typ := range []string{"INTEGER); DROP TABLE x;--", "VARCHAR(0)", "VARCHAR(4001)", "DECIMAL(39,2)", "DECIMAL(3,9)"} {
				if _, err := SchemaScript(name, SchemaScriptInput{Operation: "add-column", Table: "t", Columns: []SchemaColumn{{Name: "x", Type: typ}}}); err == nil {
					t.Fatal("accepted invalid type", typ)
				}
			}
		})
	}
	for _, value := range []string{"1; DROP TABLE x", "'bad\\'", "now(); SELECT 1", "CURRENT_TIMESTAMP -- comment", "1)"} {
		if _, err := SchemaScript("postgres", SchemaScriptInput{Operation: "add-column", Table: "t", Columns: []SchemaColumn{{Name: "x", Type: "TEXT", Default: value}}}); err == nil {
			t.Fatal("accepted unsafe default", value)
		}
	}
	if _, err := SchemaScript("mongodb", SchemaScriptInput{Table: "t"}); err == nil {
		t.Fatal("unsupported engine accepted")
	}
	if _, err := SchemaScript("sqlite", SchemaScriptInput{Operation: "create-table", Table: "t", Columns: []SchemaColumn{{Name: "ID", Type: "INTEGER"}, {Name: "id", Type: "TEXT"}}}); err == nil {
		t.Fatal("duplicate columns accepted")
	}
}

func TestSchemaScriptsExecuteSQLiteLifecycle(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	operations := []SchemaScriptInput{
		{Operation: "create-table", Schema: "main", Table: "quoted table", Columns: []SchemaColumn{{Name: "id", Type: "INTEGER", Primary: true}, {Name: "name", Type: "TEXT", Nullable: true, Default: "'İstanbul'"}}},
		{Operation: "add-column", Schema: "main", Table: "quoted table", Columns: []SchemaColumn{{Name: "active", Type: "BOOLEAN", Nullable: false, Default: "TRUE"}}},
		{Operation: "rename-column", Schema: "main", Table: "quoted table", Name: "name", NewName: "display name"},
		{Operation: "rename-table", Schema: "main", Table: "quoted table", NewName: "renamed"},
	}
	for _, in := range operations {
		query, err := SchemaScript("sqlite", in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(query); err != nil {
			t.Fatal(query, err)
		}
	}
	if _, err = db.Exec(`INSERT INTO renamed(id) VALUES(1)`); err != nil {
		t.Fatal(err)
	}
	var name string
	var active int
	if err = db.QueryRow(`SELECT "display name",active FROM renamed WHERE id=1`).Scan(&name, &active); err != nil || name != "İstanbul" || active != 1 {
		t.Fatal(name, active, err)
	}
	for _, in := range []SchemaScriptInput{{Operation: "drop-column", Table: "renamed", Name: "active"}, {Operation: "drop-table", Table: "renamed"}} {
		query, err := SchemaScript("sqlite", in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(query); err != nil {
			t.Fatal(query, err)
		}
	}
}

func TestSchemaScriptRejectsUnsupportedAddColumnConstraints(t *testing.T) {
	for _, test := range []struct {
		engine string
		column SchemaColumn
	}{
		{"duckdb", SchemaColumn{Name: "x", Type: "INTEGER", Nullable: false}},
		{"sqlite", SchemaColumn{Name: "created", Type: "TIMESTAMP", Nullable: true, Default: "CURRENT_TIMESTAMP"}},
	} {
		if _, err := SchemaScript(test.engine, SchemaScriptInput{Operation: "add-column", Table: "t", Columns: []SchemaColumn{test.column}}); err == nil {
			t.Fatal("unsupported add-column form accepted", test.engine)
		}
	}
}
