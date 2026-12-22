package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A SQL Server batch returns a result per SELECT. The JSON reply holds the
// first; it must say more followed, and must not answer success when a later
// statement of the batch failed.
func TestLiveMSSQLJSONQueryReportsTheRestOfABatch(t *testing.T) {
	password := os.Getenv("ROWSET_MATRIX_MSSQL_PASSWORD")
	if password == "" {
		t.Skip("ROWSET_MATRIX_MSSQL_PASSWORD is not configured")
	}
	s, identity := personalServer(t)
	call := func(handler http.HandlerFunc, id string, body any) *httptest.ResponseRecorder {
		t.Helper()
		encoded, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/", bytes.NewReader(encoded)).WithContext(context.WithValue(context.Background(), contextKey{}, identity))
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	created := call(s.createConnection, "", map[string]any{"name": "mssql", "engine": "mssql", "host": "127.0.0.1", "port": liveSQLPort(t, "mssql", 51433), "database": "master", "environment": "dev", "connectionUsername": "sa", "password": password, "tlsRequired": false})
	var connection struct{ ID string }
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", created.Code, created.Body.String())
	}
	query := func(sql string) map[string]any {
		t.Helper()
		w := call(s.runQuery, connection.ID, map[string]any{"sql": sql, "database": "master"})
		var reply map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatalf("%s: %d %s", sql, w.Code, w.Body.String())
		}
		return reply
	}
	if reply := query("SELECT 1 AS a"); reply["moreResultSets"] != nil || reply["error"] != nil {
		t.Fatalf("one result announced more: %v", reply)
	}
	if reply := query("SELECT 1 AS a; SELECT 2 AS b"); reply["moreResultSets"] != true || !strings.Contains(reply["notice"].(string), "x-ndjson") {
		t.Fatalf("a second result was dropped silently: %v", reply)
	}
	if reply := query("SELECT 1 AS a; SELECT 1 / 0 AS b"); reply["error"] == nil || !strings.Contains(reply["error"].(string), "zero") {
		t.Fatalf("a failing second statement answered success: %v", reply)
	}
}
