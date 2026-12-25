package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLiveCassandraWritesBackUpRestoreAndExport runs CQL through the HTTP
// handlers: an UPDATE and a DELETE keep a backup that puts the row back, an
// export holds the rows, and a policy on the table refuses all of it.
func TestLiveCassandraWritesBackUpRestoreAndExport(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_CASSANDRA_HOST")
	if host == "" {
		t.Skip("cassandra test server not configured")
	}
	port := 9042
	if v := os.Getenv("ROWSET_TEST_CASSANDRA_PORT"); v != "" {
		var err error
		if port, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	s, identity := personalServer(t)
	body, _ := json.Marshal(map[string]any{"name": "cassandra", "engine": "cassandra", "host": host, "port": port, "database": "system", "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	send := func(handler func(http.ResponseWriter, *http.Request), id string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		encoded, _ := json.Marshal(payload)
		w := httptest.NewRecorder()
		r := personalRequest(identity, string(encoded))
		r.SetPathValue("id", id)
		handler(w, r)
		return w
	}
	keyspace := "rowset_api_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	table := keyspace + ".people"
	query := func(cql string, backup bool) map[string]any {
		t.Helper()
		w := send(s.cassandraQuery, connection.ID, map[string]any{"query": cql, "keyspace": "system", "backup": backup})
		var response map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatalf("%s: %d %s", cql, w.Code, w.Body.String())
		}
		return response
	}
	query("CREATE KEYSPACE "+keyspace+" WITH replication = {'class':'SimpleStrategy','replication_factor':1}", false)
	query("CREATE TABLE "+table+" (id int PRIMARY KEY, name text)", false)
	query("INSERT INTO "+table+" (id, name) VALUES (1, 'ada')", false)
	name := func() string { return fmt.Sprint(query("SELECT name FROM "+table+" WHERE id = 1", false)["rows"]) }

	for cql, after := range map[string]string{
		"UPDATE " + table + " SET name = 'grace' WHERE id = 1": "[[grace]]",
		"DELETE FROM " + table + " WHERE id = 1":               "<nil>",
	} {
		backup, _ := query(cql, true)["backup"].(map[string]any)
		if backup == nil || name() != after {
			t.Fatalf("%s: backup %v, row %s", cql, backup, name())
		}
		if w := send(s.applyRowBackup, backup["id"].(string), nil); w.Code != http.StatusOK || name() != "[[ada]]" {
			t.Fatalf("restore after %s: %d %s, row %s", cql, w.Code, w.Body.String(), name())
		}
	}

	export := map[string]any{"format": "csv", "schema": keyspace, "table": "people"}
	if w := send(s.exportTable, connection.ID, export); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "1,ada") {
		t.Fatalf("export: %d %s", w.Code, w.Body.String())
	}
	if w := send(s.createCustomPolicy, "", map[string]any{"name": "no people", "kind": "deny_table", "config": "people"}); w.Code != http.StatusCreated {
		t.Fatalf("policy: %d %s", w.Code, w.Body.String())
	}
	if w := send(s.exportTable, connection.ID, export); w.Code != http.StatusForbidden {
		t.Fatalf("blocked table exported: %d %s", w.Code, w.Body.String())
	}
	if w := send(s.cassandraQuery, connection.ID, map[string]any{"query": "SELECT * FROM " + table, "keyspace": "system"}); w.Code != http.StatusForbidden {
		t.Fatalf("blocked table read: %d %s", w.Code, w.Body.String())
	}
}
