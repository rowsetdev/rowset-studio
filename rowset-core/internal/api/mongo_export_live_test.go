package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLiveMongoExportWholeCollection exports every document of a collection
// as JSON and CSV, as Compass's Export Collection does, and the row limit
// policy cuts it short with the truncated header set. The same collection
// feeds the schema analysis (Compass's Schema tab).
func TestLiveMongoExportWholeCollection(t *testing.T) {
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
	settings, _ := json.Marshal(map[string]any{"name": "mongo-export", "engine": "mongodb", "host": host, "port": port, "database": "rowset_test", "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(settings)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	collection := "rowset_export_probe_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	send := func(handler func(http.ResponseWriter, *http.Request), payload string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, payload)
		r.SetPathValue("id", connection.ID)
		handler(w, r)
		return w
	}
	policy := func(key, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, body)
		r.SetPathValue("key", key)
		s.togglePolicy(w, r)
		if w.Code >= 300 {
			t.Fatalf("policy %s: %d %s", key, w.Code, w.Body.String())
		}
	}
	documents := make([]string, 0, 12001)
	for index := range 12001 {
		documents = append(documents, `{"_id":`+strconv.Itoa(index)+`,"name":"row `+strconv.Itoa(index)+`"}`)
	}
	documents[3] = `{"_id":3,"name":"İstanbul, \"quoted\"","tags":["a","b"],"at":{"$date":"2026-12-22T03:00:00Z"}}`
	for start := 0; start < len(documents); start += 5000 {
		batch := documents[start:min(start+5000, len(documents))]
		if w := send(s.mongoInsertMany, `{"collection":"`+collection+`","documents":[`+strings.Join(batch, ",")+`]}`); w.Code != http.StatusOK {
			t.Fatalf("insertMany: %d %s", w.Code, w.Body.String())
		}
	}
	t.Cleanup(func() {
		policy("deny_drop", `{"enabled":false}`)
		send(s.mongoCollectionDDL, `{"collection":"`+collection+`","operation":"drop"}`)
	})
	policy("limit_rows", `{"enabled":false}`)
	jsonExport := send(s.exportTable, `{"table":"`+collection+`","format":"json"}`)
	if jsonExport.Code != http.StatusOK || jsonExport.Header().Get("X-Rowset-Rows") != "12001" || jsonExport.Header().Get("X-Rowset-Truncated") != "" {
		t.Fatalf("json export: %d %v %.300s", jsonExport.Code, jsonExport.Header(), jsonExport.Body.String())
	}
	var exported []map[string]any
	if err := json.Unmarshal(jsonExport.Body.Bytes(), &exported); err != nil || len(exported) != 12001 {
		t.Fatalf("json export holds %d documents: %v", len(exported), err)
	}
	if !strings.Contains(jsonExport.Body.String(), `"$date":"2026-12-22T03:00:00Z"`) {
		t.Fatal("json export lost the date type")
	}
	csvExport := send(s.exportTable, `{"table":"`+collection+`","format":"csv"}`)
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(csvExport.Body.String(), "\ufeff"))).ReadAll()
	if csvExport.Code != http.StatusOK || err != nil || len(records) != 12002 {
		t.Fatalf("csv export: %d rows=%d err=%v", csvExport.Code, len(records), err)
	}
	if strings.Join(records[0], ",") != "_id,name,tags,at" || strings.Join(records[4], "|") != `3|İstanbul, "quoted"|["a","b"]|2026-12-22T03:00:00Z` {
		t.Fatalf("csv header %q, row 3 %q", records[0], records[4])
	}
	policy("limit_rows", `{"enabled":true,"value":"100"}`)
	limited := send(s.exportTable, `{"table":"`+collection+`","format":"json"}`)
	if limited.Header().Get("X-Rowset-Rows") != "100" || limited.Header().Get("X-Rowset-Truncated") != "true" {
		t.Fatalf("limited export: %v", limited.Header())
	}
	analyze := func(query string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, "")
		r.URL.RawQuery = query
		r.SetPathValue("id", connection.ID)
		s.mongoAnalyzeSchema(w, r)
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body
	}
	// limit_rows (still 100) caps the sample like any other read.
	if code, body := analyze("collection=" + collection + "&sample=500"); code != http.StatusOK || body["sampled"] != float64(100) {
		t.Fatalf("limited schema analysis: %d %v", code, body)
	}
	policy("limit_rows", `{"enabled":false}`)
	code, body := analyze("collection=" + collection + "&sample=10000")
	if code != http.StatusOK || body["sampled"] != float64(10000) {
		t.Fatalf("schema analysis: %d %.300v", code, body)
	}
	// The sample may miss the one document with tags and at; every document
	// has _id and name.
	fields, _ := json.Marshal(body["fields"].([]any)[:2])
	if want := `[{"count":10000,"path":"_id","types":[{"count":10000,"type":"Int32"}]},{"count":10000,"path":"name","types":[{"count":10000,"type":"String"}]}]`; string(fields) != want {
		t.Fatalf("fields = %s", fields)
	}
	if code, _ := analyze("collection=" + collection + "&sample=0"); code != http.StatusBadRequest {
		t.Fatalf("sample=0: %d", code)
	}
	if w := send(s.exportTable, `{"sql":"db.c.find()","format":"csv"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("an editor export for MongoDB should be refused: %d %s", w.Code, w.Body.String())
	}
}
