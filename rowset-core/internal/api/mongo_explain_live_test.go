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

// liveMongo is a personal server with one connection to the live MongoDB
// test server, and a scratch collection dropped when the test ends.
type liveMongo struct {
	server     *Server
	collection string
	send       func(handler func(http.ResponseWriter, *http.Request), payload string) *httptest.ResponseRecorder
	get        func(handler func(http.ResponseWriter, *http.Request), query string) *httptest.ResponseRecorder
	policy     func(key, body string)
}

func newLiveMongo(t *testing.T, prefix string) liveMongo {
	t.Helper()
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
	settings, _ := json.Marshal(map[string]any{"name": prefix, "engine": "mongodb", "host": host, "port": port, "database": "rowset_test", "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(settings)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	live := liveMongo{server: s, collection: prefix + "_" + strconv.FormatInt(time.Now().UnixNano(), 36)}
	live.send = func(handler func(http.ResponseWriter, *http.Request), payload string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, payload)
		r.SetPathValue("id", connection.ID)
		handler(w, r)
		return w
	}
	live.get = func(handler func(http.ResponseWriter, *http.Request), query string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, "")
		r.URL.RawQuery = query
		r.SetPathValue("id", connection.ID)
		handler(w, r)
		return w
	}
	live.policy = func(key, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, body)
		r.SetPathValue("key", key)
		s.togglePolicy(w, r)
		if w.Code >= 300 {
			t.Fatalf("policy %s: %d %s", key, w.Code, w.Body.String())
		}
	}
	t.Cleanup(func() {
		live.policy("deny_drop", `{"enabled":false}`)
		live.send(s.mongoCollectionDDL, `{"collection":"`+live.collection+`","operation":"drop"}`)
	})
	return live
}

// TestLiveMongoExplain returns find and aggregate plans in the shape Studio's
// Plan view reads: a collection scan without an index, an index scan with
// one, actual counts with analyze, and the read policies applied first.
func TestLiveMongoExplain(t *testing.T) {
	live := newLiveMongo(t, "rowset_explain_probe")
	s := live.server
	documents := make([]string, 0, 2000)
	for index := range 2000 {
		documents = append(documents, `{"_id":`+strconv.Itoa(index)+`,"item":"item `+strconv.Itoa(index%40)+`","qty":`+strconv.Itoa(index%7)+`}`)
	}
	if w := live.send(s.mongoInsertMany, `{"collection":"`+live.collection+`","documents":[`+strings.Join(documents, ",")+`]}`); w.Code != http.StatusOK {
		t.Fatalf("insertMany: %d %s", w.Code, w.Body.String())
	}
	explain := func(body string) (int, map[string]any, string) {
		t.Helper()
		w := live.send(s.mongoExplain, `{"collection":"`+live.collection+`",`+body+`}`)
		var reply struct {
			Engine, Format, Plan string
			Analyzed             bool
		}
		if w.Code != http.StatusOK {
			return w.Code, nil, w.Body.String()
		}
		var plan map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || reply.Engine != "mongodb" || reply.Format != "json" || json.Unmarshal([]byte(reply.Plan), &plan) != nil {
			t.Fatalf("explain reply: %v %s", err, w.Body.String())
		}
		return w.Code, plan, reply.Plan
	}
	filter := `"filter":{"item":"item 3"}`
	_, plan, text := explain(filter + `,"analyze":true`)
	stats, _ := plan["executionStats"].(map[string]any)
	if stats == nil || stats["nReturned"] != float64(50) || stats["totalDocsExamined"] != float64(2000) || !strings.Contains(text, "COLLSCAN") {
		t.Fatalf("collection scan plan: %.600s", text)
	}
	if w := live.send(s.mongoCollectionDDL, `{"collection":"`+live.collection+`","operation":"createIndex","keys":{"item":1}}`); w.Code != http.StatusOK {
		t.Fatalf("createIndex: %d %s", w.Code, w.Body.String())
	}
	_, plan, text = explain(filter + `,"sort":{"qty":-1},"analyze":true`)
	stats, _ = plan["executionStats"].(map[string]any)
	if stats == nil || stats["totalDocsExamined"] != float64(50) || !strings.Contains(text, "IXSCAN") || !strings.Contains(text, "item_1") {
		t.Fatalf("index scan plan: %.600s", text)
	}
	if _, plan, _ = explain(filter); plan["executionStats"] != nil || plan["queryPlanner"] == nil {
		t.Fatalf("planner-only explain ran the query: %v", plan)
	}
	if _, _, text = explain(`"pipeline":[{"$match":{"qty":{"$gt":3}}},{"$group":{"_id":"$item","n":{"$sum":1}}}],"analyze":true`); !strings.Contains(text, "$group") && !strings.Contains(text, "GROUP") {
		t.Fatalf("aggregate plan: %.600s", text)
	}
	if code, _, body := explain(`"pipeline":[{"$out":"copy"}]`); code != http.StatusBadRequest {
		t.Fatalf("a writing pipeline was explained: %d %s", code, body)
	}
	// Explain does not count as use; a find on item does (Compass's Indexes
	// tab: usage since, and size).
	if w := live.send(s.mongoFind, `{"collection":"`+live.collection+`",`+filter+`}`); w.Code != http.StatusOK {
		t.Fatalf("find: %d %s", w.Code, w.Body.String())
	}
	w := live.get(s.mongoIndexes, "collection="+live.collection)
	var listed struct {
		Indexes []map[string]any
		Stats   map[string]struct {
			Ops   int64
			Since string
			Size  *int64
		}
		StatsError string
	}
	if json.Unmarshal(w.Body.Bytes(), &listed) != nil || len(listed.Indexes) != 2 || listed.StatsError != "" {
		t.Fatalf("indexes: %d %s", w.Code, w.Body.String())
	}
	if item := listed.Stats["item_1"]; item.Ops < 1 || item.Since == "" || item.Size == nil || *item.Size <= 0 || listed.Stats["_id_"].Size == nil {
		t.Fatalf("index stats: %s", w.Body.String())
	}
	// limit_rows caps an analyzed explain the way it caps running the find.
	live.policy("limit_rows", `{"enabled":true,"value":"100"}`)
	t.Cleanup(func() { live.policy("limit_rows", `{"enabled":false}`) })
	_, plan, text = explain(`"filter":{},"limit":1000,"analyze":true`)
	if stats, _ = plan["executionStats"].(map[string]any); stats == nil || stats["nReturned"] != float64(100) {
		t.Fatalf("limit_rows did not cap the explained find: %.600s", text)
	}
}
