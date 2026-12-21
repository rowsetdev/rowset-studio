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

// TestLiveMongoManyWritesBackUpEveryDocument runs updateMany and deleteMany
// with row backups: each backup holds every document the write changed, and
// applying it puts all of them back.
func TestLiveMongoManyWritesBackUpEveryDocument(t *testing.T) {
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
	body, _ := json.Marshal(map[string]any{"name": "mongo-many", "engine": "mongodb", "host": host, "port": port, "database": "rowset_test", "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	collection := "rowset_many_probe_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	call := func(handler func(http.ResponseWriter, *http.Request), id, payload string) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, payload)
		r.SetPathValue("id", id)
		handler(w, r)
		var response map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatalf("%s: %d %s", payload, w.Code, w.Body.String())
		}
		return response
	}
	count := func(filter string) int {
		t.Helper()
		response := call(s.mongoFind, connection.ID, `{"collection":"`+collection+`","filter":`+filter+`,"limit":100}`)
		documents, _ := response["documents"].([]any)
		return len(documents)
	}
	call(s.mongoInsertMany, connection.ID, `{"collection":"`+collection+`","documents":[{"_id":1,"tier":"a","n":1},{"_id":2,"tier":"a","n":2},{"_id":3,"tier":"b","n":3}]}`)

	updated := call(s.mongoUpdate, connection.ID, `{"collection":"`+collection+`","filter":{"tier":"a"},"update":{"$set":{"n":0}},"many":true,"backup":true}`)
	backup, _ := updated["backup"].(map[string]any)
	if updated["modifiedCount"] != float64(2) || backup["rows"] != float64(2) {
		t.Fatalf("updateMany: %v", updated)
	}
	if count(`{"n":0}`) != 2 {
		t.Fatal("updateMany changed fewer than every match")
	}
	call(s.applyRowBackup, backup["id"].(string), "")
	if count(`{"n":0}`) != 0 || count(`{"n":2}`) != 1 {
		t.Fatal("restoring the updateMany backup did not put both documents back")
	}

	deleted := call(s.mongoDelete, connection.ID, `{"collection":"`+collection+`","filter":{"tier":"a"},"many":true,"backup":true}`)
	backup, _ = deleted["backup"].(map[string]any)
	if deleted["deletedCount"] != float64(2) || backup["rows"] != float64(2) || count(`{}`) != 1 {
		t.Fatalf("deleteMany: %v", deleted)
	}
	call(s.applyRowBackup, backup["id"].(string), "")
	if count(`{}`) != 3 {
		t.Fatal("restoring the deleteMany backup did not re-insert both documents")
	}

	// Without a predicate, deleteMany is refused like DELETE without WHERE.
	w = httptest.NewRecorder()
	r := personalRequest(identity, `{"collection":"`+collection+`","filter":{},"many":true}`)
	r.SetPathValue("id", connection.ID)
	s.mongoDelete(w, r)
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "WHERE") {
		t.Fatalf("deleteMany({}) was not refused: %d %s", w.Code, w.Body.String())
	}
	if count(`{}`) != 3 {
		t.Fatal("refused deleteMany removed documents")
	}
}
