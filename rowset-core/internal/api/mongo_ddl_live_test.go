package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLiveMongoCollectionDDL creates a unique index that then refuses a
// duplicate, lists it, and drops index and collection only once "no DROP"
// is off - the way a DROP INDEX or DROP TABLE is governed on SQL.
func TestLiveMongoCollectionDDL(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_MONGODB_HOST")
	if host == "" {
		t.Skip("mongodb test server not configured")
	}
	port := 57017
	if v := os.Getenv("ROWSET_MATRIX_MONGODB_PORT"); v != "" {
		var err error
		if port, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	s, identity := personalServer(t)
	settings, _ := json.Marshal(map[string]any{"name": "mongo-ddl", "engine": "mongodb", "host": host, "port": port, "database": "rowset_test", "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(settings)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	collection := "rowset_ddl_probe_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	send := func(handler func(http.ResponseWriter, *http.Request), payload string) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, payload)
		r.SetPathValue("id", connection.ID)
		handler(w, r)
		return w.Code, w.Body.String()
	}
	must := func(handler func(http.ResponseWriter, *http.Request), payload string) string {
		t.Helper()
		code, body := send(handler, payload)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", payload, code, body)
		}
		return body
	}
	ddl := func(operation, extra string) (int, string) {
		return send(s.mongoCollectionDDL, `{"collection":"`+collection+`","operation":"`+operation+`"`+extra+`}`)
	}
	if code, body := ddl("createCollection", ""); code != http.StatusOK {
		t.Fatalf("createCollection: %d %s", code, body)
	}
	t.Cleanup(func() {
		policy := httptest.NewRecorder()
		r := personalRequest(identity, `{"enabled":false}`)
		r.SetPathValue("key", "deny_drop")
		s.togglePolicy(policy, r)
		ddl("drop", "")
	})
	code, body := ddl("createIndex", `,"keys":{"email":1,"createdAt":-1},"options":{"name":"email_created","unique":true}`)
	if code != http.StatusOK || !strings.Contains(body, `"email_created"`) {
		t.Fatalf("createIndex: %d %s", code, body)
	}
	r := personalRequest(identity, "")
	r.SetPathValue("id", connection.ID)
	r.URL.RawQuery = "collection=" + collection
	listed := httptest.NewRecorder()
	s.mongoIndexes(listed, r)
	if !strings.Contains(listed.Body.String(), `"email_created"`) || !strings.Contains(listed.Body.String(), `"unique":true`) {
		t.Fatalf("getIndexes: %s", listed.Body.String())
	}
	must(s.mongoInsert, `{"collection":"`+collection+`","document":{"email":"a@x","createdAt":1}}`)
	if code, body := send(s.mongoInsert, `{"collection":"`+collection+`","document":{"email":"a@x","createdAt":1}}`); code == http.StatusOK || !strings.Contains(body, "duplicate key") {
		t.Fatalf("the unique index let a duplicate in: %d %s", code, body)
	}

	for _, bad := range []struct{ operation, extra, want string }{
		{"createIndex", `,"keys":{"email":2}`, "must be 1, -1"},
		{"createIndex", `,"keys":{"email":1},"options":{"background":true}`, "not supported"},
		{"dropIndex", `,"name":"_id_"`, "cannot be dropped"},
		{"dropIndex", `,"name":"*"`, "one at a time"},
		{"rename", ``, "operation must be"},
	} {
		if code, body := ddl(bad.operation, bad.extra); code != http.StatusBadRequest || !strings.Contains(body, bad.want) {
			t.Errorf("%s %s: %d %s", bad.operation, bad.extra, code, body)
		}
	}
	for _, drop := range []struct{ operation, extra string }{{"dropIndex", `,"name":"email_created"`}, {"drop", ""}} {
		if code, body := ddl(drop.operation, drop.extra); code != http.StatusForbidden || !strings.Contains(body, "DROP") {
			t.Fatalf("%s under deny_drop: %d %s", drop.operation, code, body)
		}
	}
	policy := httptest.NewRecorder()
	pr := personalRequest(identity, `{"enabled":false}`)
	pr.SetPathValue("key", "deny_drop")
	s.togglePolicy(policy, pr)
	if code, body := ddl("dropIndex", `,"name":"email_created"`); code != http.StatusOK {
		t.Fatalf("dropIndex: %d %s", code, body)
	}
	must(s.mongoInsert, `{"collection":"`+collection+`","document":{"email":"a@x","createdAt":1}}`)
	if code, body := ddl("drop", ""); code != http.StatusOK {
		t.Fatalf("drop: %d %s", code, body)
	}
}
