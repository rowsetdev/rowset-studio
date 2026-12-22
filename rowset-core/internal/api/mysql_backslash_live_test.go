package api

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A backslash in an imported or restored value is stored once whatever the
// server's sql_mode: doubling it, as the literals did, stored two on a server
// running with NO_BACKSLASH_ESCAPES.
func TestLiveMySQLBackslashesSurviveImportAndRestoreInEveryMode(t *testing.T) {
	for _, engine := range importEngines {
		if engine.engine != "mysql" && engine.engine != "mariadb" {
			continue
		}
		t.Run(engine.engine, func(t *testing.T) {
			password := os.Getenv(engine.passwordEnv)
			if password == "" {
				t.Skip(engine.passwordEnv + " is not configured")
			}
			port := liveSQLPort(t, engine.engine, engine.port)
			admin, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(127.0.0.1:%d)/", engine.user, password, port))
			if err != nil {
				t.Fatal(err)
			}
			defer admin.Close()
			var original string
			if err := admin.QueryRow("SELECT @@GLOBAL.sql_mode").Scan(&original); err != nil {
				t.Fatal(err)
			}
			defer func() { _, _ = admin.Exec("SET GLOBAL sql_mode = ?", original) }() // before admin closes
			const value = `C:\temp\new`
			for _, mode := range []string{original, strings.Trim(original+",NO_BACKSLASH_ESCAPES", ",")} {
				if _, err := admin.Exec("SET GLOBAL sql_mode = ?", mode); err != nil {
					t.Fatal(err)
				}
				// A new server, so its pool opens connections in this mode.
				s, identity := personalServer(t)
				body, _ := json.Marshal(map[string]any{"name": engine.engine, "engine": engine.engine, "host": "127.0.0.1", "port": port, "database": "rowset_e2e", "connectionUsername": engine.user, "password": password, "tlsMode": "disable"})
				w := httptest.NewRecorder()
				s.createConnection(w, personalRequest(identity, string(body)))
				var connection struct{ ID string }
				if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
					t.Fatalf("connection: %d %s", w.Code, w.Body.String())
				}
				query := func(sql string, backup bool) map[string]any {
					t.Helper()
					encoded, _ := json.Marshal(map[string]any{"sql": sql, "backup": backup})
					w := importCall(t, s, identity, s.runQuery, "POST", connection.ID, "", string(encoded))
					var out map[string]any
					_ = json.Unmarshal(w.Body.Bytes(), &out)
					if w.Code != http.StatusOK {
						t.Fatalf("%s: %d %s", sql, w.Code, w.Body.String())
					}
					return out
				}
				stored := func(table string) string {
					t.Helper()
					rows := query("SELECT HEX(note) FROM "+table+" WHERE id = 1", false)["rows"].([]any)
					return fmt.Sprint(rows[0].([]any)[0])
				}
				want := strings.ToUpper(hex.EncodeToString([]byte(value)))
				table := fmt.Sprintf("backslash_%d", rand.Intn(1_000_000))
				query("CREATE TABLE "+table+" (id int primary key, note varchar(40))", false)
				w = importCall(t, s, identity, s.startImport, "POST", connection.ID, "", "")
				var started struct{ ImportID string }
				if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &started) != nil {
					t.Fatalf("start: %d %s", w.Code, w.Body.String())
				}
				importCall(t, s, identity, s.appendImport, "PUT", connection.ID, started.ImportID, "id,note\n1,"+value+"\n")
				run, _ := json.Marshal(map[string]any{"table": table, "header": true, "delimiter": ",", "columns": []map[string]any{{"source": 0, "target": "id"}, {"source": 1, "target": "note"}}})
				if w := importCall(t, s, identity, s.runImport, "POST", connection.ID, started.ImportID, string(run)); w.Code != http.StatusOK {
					t.Fatalf("import: %d %s", w.Code, w.Body.String())
				}
				if got := stored(table); got != want {
					t.Fatalf("sql_mode %q: import stored %s, want %s", mode, got, want)
				}
				updated := query("UPDATE "+table+" SET note = 'changed' WHERE id = 1", true)
				backup, _ := updated["backup"].(map[string]any)
				if backup == nil {
					t.Fatalf("no backup: %v", updated)
				}
				r := personalRequest(identity, "")
				r.SetPathValue("id", backup["id"].(string))
				w = httptest.NewRecorder()
				s.rowBackupRestore(w, r)
				var script struct{ SQL string }
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &script) != nil {
					t.Fatalf("restore: %d %s", w.Code, w.Body.String())
				}
				for _, statement := range strings.Split(script.SQL, ";\n") {
					var lines []string
					for _, line := range strings.Split(statement, "\n") {
						if !strings.HasPrefix(line, "--") {
							lines = append(lines, line)
						}
					}
					if statement := strings.TrimSpace(strings.Join(lines, "\n")); statement != "" {
						query(statement, false)
					}
				}
				if got := stored(table); got != want {
					t.Fatalf("sql_mode %q: restore stored %s, want %s", mode, got, want)
				}
				_, _ = admin.Exec("DROP TABLE rowset_e2e." + table)
			}
		})
	}
}
