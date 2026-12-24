//go:build cgo

package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
)

// EXPLAIN is put in front of the statement, so one that starts with ANALYZE
// would become EXPLAIN ANALYZE and run, past every policy.
func TestExplainDoesNotRunAStatementThatStartsWithAnalyze(t *testing.T) {
	s, identity := personalServer(t)
	path := filepath.Join(t.TempDir(), "explain.duckdb")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE t AS SELECT range AS id FROM range(5)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	body, _ := json.Marshal(map[string]any{"name": "explain", "engine": "duckdb", "database": path, "readOnly": true})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	for _, statement := range []string{"ANALYZE DELETE FROM t", "analyse DELETE FROM t", "EXPLAIN ANALYZE DELETE FROM t"} {
		encoded, _ := json.Marshal(map[string]any{"sql": statement})
		if w := importCall(t, s, identity, s.explainQuery, "POST", connection.ID, "", string(encoded)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", statement, w.Code, w.Body.String())
		}
	}
	encoded, _ := json.Marshal(map[string]any{"sql": "SELECT count(*) FROM t"})
	w = importCall(t, s, identity, s.runQuery, "POST", connection.ID, "", string(encoded))
	if got := fmt.Sprint(decodeBody(t, w)["rows"]); got != "[[5]]" {
		t.Fatalf("rows after the explains: %s", got)
	}
	if w := importCall(t, s, identity, s.explainQuery, "POST", connection.ID, "", string(encoded)); w.Code != http.StatusOK {
		t.Fatalf("plain explain: %d %s", w.Code, w.Body.String())
	}
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	return out
}
