package api

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tourEngine describes how one SQL engine spells the statements of the tour.
type tourEngine struct {
	name, passwordEnv, user, schema string
	port                            int
	// file engines open a database file instead of a server.
	file bool
	// create, addColumn and index are the engine's DDL for the tour table.
	create, addColumn, index string
	// noTransactions marks engines without manual transactions.
	noTransactions bool
	// noExplain marks engines whose plans the API does not offer.
	noExplain bool
	// mutationSettles is the statement that waits for UPDATE/DELETE to apply
	// (ClickHouse mutations run in the background).
	update, delete string
}

func tourEngines() []tourEngine {
	standard := "CREATE TABLE tour_items (id INT PRIMARY KEY, name VARCHAR(50), qty INT)"
	return []tourEngine{
		{name: "postgres", passwordEnv: "ROWSET_MATRIX_POSTGRES_PASSWORD", user: "postgres", schema: "public", port: 55432, create: standard, addColumn: "ALTER TABLE tour_items ADD COLUMN note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
		{name: "mysql", passwordEnv: "ROWSET_MATRIX_MYSQL_PASSWORD", user: "root", port: 53306, create: standard, addColumn: "ALTER TABLE tour_items ADD COLUMN note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
		{name: "mariadb", passwordEnv: "ROWSET_MATRIX_MARIADB_PASSWORD", user: "root", port: 53307, create: standard, addColumn: "ALTER TABLE tour_items ADD COLUMN note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
		{name: "mssql", passwordEnv: "ROWSET_MATRIX_MSSQL_PASSWORD", user: "sa", schema: "dbo", port: 51433, create: standard, addColumn: "ALTER TABLE tour_items ADD note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
		{name: "cockroachdb", passwordEnv: "ROWSET_TOUR_COCKROACHDB", user: "root", schema: "public", port: 26257, create: standard, addColumn: "ALTER TABLE tour_items ADD COLUMN note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
		{name: "clickhouse", passwordEnv: "ROWSET_TEST_CLICKHOUSE_PASSWORD", user: "default", port: 59000,
			create: "CREATE TABLE tour_items (id Int32, name String, qty Int32) ENGINE = MergeTree ORDER BY id", addColumn: "ALTER TABLE tour_items ADD COLUMN note Nullable(String)",
			index: "ALTER TABLE tour_items ADD INDEX tour_items_name name TYPE bloom_filter GRANULARITY 1", noTransactions: true,
			update: "ALTER TABLE tour_items UPDATE qty = 20 WHERE id = 2 SETTINGS mutations_sync = 1", delete: "ALTER TABLE tour_items DELETE WHERE id = 3 SETTINGS mutations_sync = 1"},
		{name: "sqlite", file: true, create: standard, addColumn: "ALTER TABLE tour_items ADD COLUMN note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
		{name: "duckdb", file: true, schema: "main", create: standard, addColumn: "ALTER TABLE tour_items ADD COLUMN note VARCHAR(20)", index: "CREATE INDEX tour_items_name ON tour_items (name)"},
	}
}

// TestLiveFeatureTour walks one table through what a person does in Studio:
// connect, browse, query, change rows, transactions, ALTER, indexes, DDL,
// export and plans. Set ROWSET_TOUR_ENGINE to one engine name; servers use
// the ROWSET_MATRIX_* passwords and ports of the other live tests.
func TestLiveFeatureTour(t *testing.T) {
	only := os.Getenv("ROWSET_TOUR_ENGINE")
	if only == "" {
		t.Skip("ROWSET_TOUR_ENGINE is not set")
	}
	for _, engine := range tourEngines() {
		if engine.name != only {
			continue
		}
		t.Run(engine.name, func(t *testing.T) { runFeatureTour(t, engine) })
		return
	}
	t.Fatalf("unknown tour engine %q", only)
}

func runFeatureTour(t *testing.T, engine tourEngine) {
	c := newE2EClient(t)
	body := map[string]any{"name": "tour-" + engine.name, "engine": engine.name, "environment": "dev"}
	database := "rowset_e2e"
	if engine.file {
		path := filepath.Join(t.TempDir(), "tour."+engine.name)
		if err := createTourFile(engine.name, path); err != nil {
			t.Fatal(err)
		}
		body["database"], database = path, path
	} else {
		password := os.Getenv(engine.passwordEnv)
		if password == "" && engine.name != "cockroachdb" {
			t.Skip(engine.passwordEnv + " is not configured")
		}
		if engine.name == "clickhouse" {
			database = "default"
		}
		body["host"], body["port"], body["database"] = "127.0.0.1", liveSQLPort(t, engine.name, engine.port), database
		body["connectionUsername"], body["password"], body["tlsMode"] = engine.user, password, "disable"
	}
	code, _, raw := c.do(t, "POST", "/api/connections", body)
	var created struct{ ID string }
	if code != http.StatusCreated || json.Unmarshal(raw, &created) != nil {
		t.Fatalf("create connection: %d %s", code, raw)
	}
	id := created.ID
	t.Cleanup(func() { c.do(t, "DELETE", "/api/connections/"+id, nil) })
	queryDB := database
	if engine.file {
		queryDB = ""
	}
	run := func(t *testing.T, sql string) map[string]any {
		t.Helper()
		code, _, raw := c.do(t, "POST", "/api/connections/"+id+"/query", map[string]any{"sql": sql, "database": queryDB})
		var result map[string]any
		_ = json.Unmarshal(raw, &result)
		if code != http.StatusOK || result["error"] != nil {
			t.Fatalf("%s: %d %.400s", sql, code, raw)
		}
		return result
	}
	scalar := func(t *testing.T, sql string) string {
		t.Helper()
		rows, _ := run(t, sql)["rows"].([]any)
		if len(rows) != 1 {
			t.Fatalf("%s: %d rows", sql, len(rows))
		}
		return fmt.Sprint(rows[0].([]any)[0])
	}
	// The tour drops its own table; the default policy forbids DROP.
	c.setPolicy(t, "deny_drop", false)
	// Leftovers of an interrupted run must not fail the tour.
	c.do(t, "POST", "/api/connections/"+id+"/query", map[string]any{"sql": "DROP TABLE tour_items", "database": queryDB})

	t.Run("connect", func(t *testing.T) {
		if code, _, raw := c.do(t, "POST", "/api/connections/"+id+"/test", nil); code != http.StatusOK {
			t.Fatalf("test connection: %d %s", code, raw)
		}
		if !engine.file {
			code, _, raw := c.do(t, "GET", "/api/connections/"+id+"/databases", nil)
			if code != http.StatusOK || !strings.Contains(string(raw), database) {
				t.Fatalf("databases: %d %.300s", code, raw)
			}
		}
	})
	t.Run("create and browse", func(t *testing.T) {
		run(t, engine.create)
		table := tourSchemaTable(t, c, id, queryDB, engine.schema)
		if len(table.Columns) != 3 {
			t.Fatalf("columns after CREATE: %+v", table.Columns)
		}
	})
	t.Run("insert, update, delete", func(t *testing.T) {
		run(t, "INSERT INTO tour_items (id, name, qty) VALUES (1, 'alpha', 1), (2, 'beta', 2), (3, 'gamma', 3)")
		update, remove := "UPDATE tour_items SET qty = 20 WHERE id = 2", "DELETE FROM tour_items WHERE id = 3"
		if engine.update != "" {
			update, remove = engine.update, engine.delete
		}
		run(t, update)
		run(t, remove)
		if got := scalar(t, "SELECT COUNT(*) FROM tour_items"); got != "2" {
			t.Fatalf("rows after delete: %s", got)
		}
		if got := scalar(t, "SELECT qty FROM tour_items WHERE id = 2"); got != "20" {
			t.Fatalf("updated qty: %s", got)
		}
	})
	if !engine.noTransactions {
		t.Run("transactions", func(t *testing.T) {
			for _, finish := range []string{"rollback", "commit"} {
				code, _, raw := c.do(t, "POST", "/api/connections/"+id+"/txn/begin", map[string]any{"database": queryDB})
				var txn struct{ TxnID string }
				if code != http.StatusOK || json.Unmarshal(raw, &txn) != nil || txn.TxnID == "" {
					t.Fatalf("begin: %d %s", code, raw)
				}
				code, _, raw = c.do(t, "POST", "/api/connections/"+id+"/txn/"+txn.TxnID+"/query", map[string]any{"sql": "INSERT INTO tour_items (id, name, qty) VALUES (10, 'txn', 1)", "database": queryDB})
				if code != http.StatusOK || strings.Contains(string(raw), `"error"`) {
					t.Fatalf("insert in transaction: %d %.300s", code, raw)
				}
				if code, _, raw = c.do(t, "POST", "/api/connections/"+id+"/txn/"+txn.TxnID+"/"+finish, nil); code >= 300 {
					t.Fatalf("%s: %d %s", finish, code, raw)
				}
				want := map[string]string{"rollback": "0", "commit": "1"}[finish]
				if got := scalar(t, "SELECT COUNT(*) FROM tour_items WHERE id = 10"); got != want {
					t.Fatalf("after %s: %s rows", finish, got)
				}
			}
		})
	}
	t.Run("alter and index", func(t *testing.T) {
		run(t, engine.addColumn)
		run(t, engine.index)
		table := tourSchemaTable(t, c, id, queryDB, engine.schema)
		if len(table.Columns) != 4 {
			t.Fatalf("columns after ALTER: %+v", table.Columns)
		}
		found := false
		for _, index := range table.Indexes {
			// A ClickHouse data skipping index reports its type.
			found = found || index.Name == "tour_items_name" && (engine.name != "clickhouse" || index.Method == "bloom_filter")
		}
		if !found {
			t.Errorf("index not in the schema: %+v", table.Indexes)
		}
	})
	t.Run("definition", func(t *testing.T) {
		query := url.Values{"kind": {"table"}, "schema": {engine.schema}, "name": {"tour_items"}, "database": {queryDB}}
		code, _, raw := c.do(t, "GET", "/api/connections/"+id+"/ddl?"+query.Encode(), nil)
		if code != http.StatusOK || !strings.Contains(strings.ToLower(string(raw)), "tour_items") {
			t.Fatalf("ddl: %d %.400s", code, raw)
		}
	})
	t.Run("export", func(t *testing.T) {
		code, _, raw := c.do(t, "POST", "/api/connections/"+id+"/export", map[string]any{"database": queryDB, "schema": engine.schema, "table": "tour_items", "format": "csv"})
		if code != http.StatusOK {
			t.Fatalf("export: %d %.300s", code, raw)
		}
		records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(raw), "\ufeff"))).ReadAll()
		want := 3
		if engine.noTransactions {
			want = 2
		}
		if err != nil || len(records) != want+1 || records[0][0] != "id" {
			t.Fatalf("export csv: %v %q", err, raw)
		}
	})
	if !engine.noExplain {
		t.Run("explain", func(t *testing.T) {
			code, _, raw := c.do(t, "POST", "/api/connections/"+id+"/explain", map[string]any{"sql": "SELECT * FROM tour_items WHERE name = 'alpha'", "database": queryDB})
			if code != http.StatusOK {
				t.Fatalf("explain: %d %.400s", code, raw)
			}
		})
	}
	if engine.name == "mysql" || engine.name == "mariadb" {
		t.Run("procedures and events", func(t *testing.T) {
			c.do(t, "POST", "/api/connections/"+id+"/query", map[string]any{"sql": "DROP EVENT IF EXISTS tour_cleanup", "database": queryDB})
			run(t, "CREATE EVENT tour_cleanup ON SCHEDULE EVERY 1 DAY DISABLE DO DELETE FROM tour_items WHERE qty < 0")
			t.Cleanup(func() {
				c.do(t, "POST", "/api/connections/"+id+"/query", map[string]any{"sql": "DROP EVENT IF EXISTS tour_cleanup", "database": queryDB})
			})
			query := url.Values{"refresh": {"1"}, "database": {queryDB}}
			code, _, raw := c.do(t, "GET", "/api/connections/"+id+"/schema?"+query.Encode(), nil)
			if code != http.StatusOK || !strings.Contains(string(raw), `{"kind":"event","name":"tour_cleanup"}`) {
				t.Fatalf("event not in the schema: %d %.600s", code, raw)
			}
			// A procedure's SELECTs come back as results, both of them.
			c.do(t, "POST", "/api/connections/"+id+"/query", map[string]any{"sql": "DROP PROCEDURE IF EXISTS tour_report", "database": queryDB})
			run(t, "CREATE PROCEDURE tour_report() BEGIN SELECT COUNT(*) AS n FROM tour_items; SELECT MAX(id) AS top FROM tour_items; END")
			t.Cleanup(func() {
				c.do(t, "POST", "/api/connections/"+id+"/query", map[string]any{"sql": "DROP PROCEDURE IF EXISTS tour_report", "database": queryDB})
			})
			if code, rows, complete := c.stream(t, id, map[string]any{"sql": "CALL tour_report()", "database": queryDB}); code != http.StatusOK || rows != 2 || complete["error"] != nil {
				t.Fatalf("CALL results: %d, %d rows, %v", code, rows, complete)
			}
			ddl := url.Values{"kind": {"event"}, "name": {"tour_cleanup"}, "database": {queryDB}}
			code, _, raw = c.do(t, "GET", "/api/connections/"+id+"/ddl?"+ddl.Encode(), nil)
			if code != http.StatusOK || !strings.Contains(string(raw), "CREATE") || !strings.Contains(string(raw), "EVENT") {
				t.Fatalf("event definition: %d %.400s", code, raw)
			}
		})
	}
	t.Run("drop", func(t *testing.T) {
		run(t, "DROP TABLE tour_items")
	})
}

type tourTable struct {
	Name    string `json:"name"`
	Columns []struct {
		Name string `json:"name"`
		PK   bool   `json:"pk"`
	} `json:"columns"`
	Indexes []struct {
		Name   string `json:"name"`
		Method string `json:"method"`
	} `json:"indexes"`
}

// tourSchemaTable refreshes the schema as Studio's explorer does and returns
// the tour table.
func tourSchemaTable(t *testing.T, c *e2eClient, id, database, schema string) tourTable {
	t.Helper()
	query := url.Values{"refresh": {"1"}, "database": {database}}
	code, _, raw := c.do(t, "GET", "/api/connections/"+id+"/schema?"+query.Encode(), nil)
	var body struct {
		Schemas []struct {
			Name   string      `json:"name"`
			Tables []tourTable `json:"tables"`
		} `json:"schemas"`
	}
	if code != http.StatusOK || json.Unmarshal(raw, &body) != nil {
		t.Fatalf("schema: %d %.400s", code, raw)
	}
	for _, s := range body.Schemas {
		for _, table := range s.Tables {
			if table.Name == "tour_items" && (schema == "" || s.Name == schema || s.Name == "") {
				return table
			}
		}
	}
	t.Fatalf("tour_items not in the schema: %.600s", raw)
	return tourTable{}
}

// createTourFile makes an empty database file the way the person's own tool
// would, so the tour opens an existing file.
func createTourFile(driver, path string) error {
	db, err := sql.Open(driver, path)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("CREATE TABLE tour_seed (id INTEGER)")
	return err
}
