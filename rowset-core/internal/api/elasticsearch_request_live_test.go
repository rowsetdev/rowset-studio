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

// TestLiveElasticsearchRequestRunsDevToolsRequestsUnderTheGuardrails runs
// Kibana Dev Tools style requests through /elasticsearch/request: index
// creation and a mapping change, document writes with a row backup that
// restores the document, a search capped at the read limit, _cat as text,
// HEAD as exists, and the refusals: _delete_by_query on every document,
// deleting the index under deny_drop, and cluster administration.
func TestLiveElasticsearchRequestRunsDevToolsRequestsUnderTheGuardrails(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_ELASTICSEARCH_HOST")
	if host == "" {
		t.Skip("elasticsearch test server not configured")
	}
	port := 9200
	if v := os.Getenv("ROWSET_TEST_ELASTICSEARCH_PORT"); v != "" {
		var err error
		if port, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	s, identity := personalServer(t)
	body, _ := json.Marshal(map[string]any{"name": "es-request", "engine": "elasticsearch", "host": host, "port": port, "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	send := func(handler func(http.ResponseWriter, *http.Request), id, payload string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, payload)
		r.SetPathValue("id", id)
		handler(w, r)
		var response map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &response)
		return w.Code, response
	}
	request := func(backup bool, method, path, body string) map[string]any {
		t.Helper()
		payload := map[string]any{"method": method, "path": path, "backup": backup}
		if body != "" {
			payload["body"] = json.RawMessage(body)
		}
		encoded, _ := json.Marshal(payload)
		code, response := send(s.elasticsearchRequest, connection.ID, string(encoded))
		if code != http.StatusOK {
			t.Fatalf("%s %s: %d %v", method, path, code, response)
		}
		return response
	}
	refused := func(method, path, body, want string) {
		t.Helper()
		payload := map[string]any{"method": method, "path": path}
		if body != "" {
			payload["body"] = json.RawMessage(body)
		}
		encoded, _ := json.Marshal(payload)
		code, response := send(s.elasticsearchRequest, connection.ID, string(encoded))
		text, _ := json.Marshal(response)
		if code == http.StatusOK || !strings.Contains(string(text), want) {
			t.Errorf("%s %s: %d %s, want %q", method, path, code, text, want)
		}
	}
	policy := func(key string, enabled bool, value string) {
		t.Helper()
		payload := map[string]any{"enabled": enabled}
		if value != "" {
			payload["value"] = value
		}
		encoded, _ := json.Marshal(payload)
		w := httptest.NewRecorder()
		r := personalRequest(identity, string(encoded))
		r.SetPathValue("key", key)
		s.togglePolicy(w, r)
		if w.Code >= 300 {
			t.Fatalf("policy %s: %d %s", key, w.Code, w.Body.String())
		}
	}
	index := "rowset-request-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	request(false, "PUT", "/"+index, `{"mappings":{"properties":{"name":{"type":"keyword"}}}}`)
	t.Cleanup(func() {
		policy("deny_drop", false, "")
		request(false, "DELETE", "/"+index, "")
	})
	request(false, "PUT", "/"+index+"/_mapping", `{"properties":{"qty":{"type":"integer"}}}`)
	request(false, "PUT", "/"+index+"/_doc/1?refresh=true", `{"name":"lamp","qty":1}`)
	request(false, "POST", "/"+index+"/_doc?refresh=true", `{"name":"desk","qty":2}`)

	changed := request(true, "POST", "/"+index+"/_update/1?refresh=true", `{"doc":{"qty":5}}`)
	backup, _ := changed["backup"].(map[string]any)
	if backup == nil {
		t.Fatalf("update with backup: %v", changed)
	}
	if code, response := send(s.applyRowBackup, backup["id"].(string), ""); code != http.StatusOK {
		t.Fatalf("restore: %d %v", code, response)
	}
	got := request(false, "GET", "/"+index+"/_doc/1", "")["result"].(map[string]any)["_source"].(map[string]any)
	if got["qty"] != float64(1) {
		t.Fatalf("document after restore: %v", got)
	}
	// The document editor's own update and delete keep the same backups.
	for _, step := range []struct {
		handler func(http.ResponseWriter, *http.Request)
		payload string
	}{
		{s.elasticsearchUpdate, `{"index":"` + index + `","id":"1","doc":{"qty":9},"backup":true}`},
		{s.elasticsearchDelete, `{"index":"` + index + `","id":"1","backup":true}`},
	} {
		code, response := send(step.handler, connection.ID, step.payload)
		saved, _ := response["backup"].(map[string]any)
		if code != http.StatusOK || saved == nil {
			t.Fatalf("%s: %d %v", step.payload, code, response)
		}
		if code, response := send(s.applyRowBackup, saved["id"].(string), ""); code != http.StatusOK {
			t.Fatalf("restore after %s: %d %v", step.payload, code, response)
		}
		got := request(false, "GET", "/"+index+"/_doc/1", "")["result"].(map[string]any)["_source"].(map[string]any)
		if got["qty"] != float64(1) {
			t.Fatalf("after restoring %s: %v", step.payload, got)
		}
	}
	request(false, "POST", "/"+index+"/_refresh", "")

	policy("limit_rows", true, "1")
	search := request(false, "POST", "/"+index+"/_search", `{"size":50,"query":{"match_all":{}}}`)
	hits := search["result"].(map[string]any)["hits"].(map[string]any)["hits"].([]any)
	if len(hits) != 1 || search["truncated"] != true {
		t.Fatalf("search capped at 1: %d hits, truncated %v", len(hits), search["truncated"])
	}
	policy("limit_rows", true, "10000")
	if text, _ := request(false, "GET", "/_cat/indices/"+index+"?h=index", "")["text"].(string); strings.TrimSpace(text) != index {
		t.Fatalf("_cat text: %q", text)
	}
	if exists := request(false, "HEAD", "/"+index+"-missing", "")["result"].(map[string]any)["exists"]; exists != false {
		t.Fatalf("HEAD on a missing index: %v", exists)
	}

	refused("POST", "/"+index+"/_delete_by_query", `{"query":{"match_all":{}}}`, "WHERE")
	refused("POST", "/"+index+"/_delete_by_query", "", "WHERE")
	refused("DELETE", "/"+index, "", "DROP")
	refused("PUT", "/_cluster/settings", `{"persistent":{}}`, "cluster administration")
	refused("GET", "/"+index+"/_doc/404", "", "404")
	request(false, "POST", "/"+index+"/_delete_by_query?refresh=true", `{"query":{"term":{"name":"desk"}}}`)
	count := request(false, "GET", "/"+index+"/_count", "")["result"].(map[string]any)["count"]
	if count != float64(1) {
		t.Fatalf("count after a narrowed _delete_by_query: %v", count)
	}
}
