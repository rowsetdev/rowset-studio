package engine

import (
	"net/url"
	"strings"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func TestParseElasticsearchRequest(t *testing.T) {
	for _, test := range []struct {
		method, path, body string
		kind               sqlguard.Kind
		index, doc         string
		where, drop        bool
		err                string
	}{
		{method: "GET", path: "/", kind: sqlguard.Select},
		{method: "get", path: "_cat/indices?v", kind: sqlguard.Select},
		{method: "GET", path: "/orders/_search", kind: sqlguard.Select, index: "orders"},
		{method: "POST", path: "/orders/_search", kind: sqlguard.Select, index: "orders"},
		{method: "POST", path: "/_search/scroll", kind: sqlguard.Select},
		{method: "POST", path: "/_sql?format=txt", kind: sqlguard.Select},
		{method: "POST", path: "/_query?format=txt", body: `{"query":"FROM orders | LIMIT 5"}`, kind: sqlguard.Select},
		{method: "PUT", path: "/orders", kind: sqlguard.DDL, index: "orders"},
		{method: "DELETE", path: "/orders", kind: sqlguard.DDL, index: "orders", drop: true},
		{method: "PUT", path: "/orders/_mapping", kind: sqlguard.DDL, index: "orders"},
		{method: "POST", path: "/orders/_close", kind: sqlguard.DDL, index: "orders"},
		{method: "PUT", path: "/orders/_doc/7", kind: sqlguard.Update, index: "orders", doc: "7", where: true},
		{method: "POST", path: "/orders/_doc", kind: sqlguard.Insert, index: "orders"},
		{method: "POST", path: "/orders/_update/7", kind: sqlguard.Update, index: "orders", doc: "7", where: true},
		{method: "DELETE", path: "/orders/_doc/7", kind: sqlguard.Delete, index: "orders", doc: "7", where: true},
		{method: "POST", path: "/orders/_delete_by_query", body: `{"query":{"term":{"a":1}}}`, kind: sqlguard.Delete, index: "orders", where: true},
		{method: "POST", path: "/orders/_delete_by_query", body: `{"query":{"match_all":{}}}`, kind: sqlguard.Delete, index: "orders"},
		{method: "POST", path: "/orders/_update_by_query", kind: sqlguard.Update, index: "orders"},
		{method: "POST", path: "/_bulk", kind: sqlguard.Update, where: true},
		{method: "DELETE", path: "/_index_template/logs", kind: sqlguard.DDL, index: "logs", drop: true},
		{method: "PUT", path: "/_cluster/settings", err: "cluster administration"},
		{method: "POST", path: "/_snapshot/repo/snap", err: "cluster administration"},
		{method: "DELETE", path: "/orders/_doc", err: "one document"},
		{method: "PATCH", path: "/orders", err: "method"},
		{method: "GET", path: "http://other:9200/", err: "relative"},
		{method: "GET", path: "/orders/../_cluster", err: ".."},
		{method: "POST", path: "/orders", err: "_doc"},
	} {
		got, err := ParseElasticsearchRequest(test.method, test.path, []byte(test.body))
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) {
				t.Errorf("%s %s: error %v, want %q", test.method, test.path, err, test.err)
			}
			continue
		}
		if err != nil || got.Kind != test.kind || got.Index != test.index || got.DocID != test.doc || got.HasWhere != test.where || got.IsDrop != test.drop {
			t.Errorf("%s %s = %+v, %v", test.method, test.path, got, err)
		}
	}
}

func TestLimitElasticsearchSearch(t *testing.T) {
	capped, lowered, err := LimitElasticsearchSearch([]byte(`{"size":500,"query":{"match_all":{}}}`), 100)
	if err != nil || !lowered || !strings.Contains(string(capped), `"size":100`) || !strings.Contains(string(capped), "match_all") {
		t.Fatalf("capped = %s, %v, %v", capped, lowered, err)
	}
	if _, lowered, _ := LimitElasticsearchSearch([]byte(`{"size":5}`), 100); lowered {
		t.Fatal("a size under the limit was lowered")
	}
	if _, lowered, _ := LimitElasticsearchSearch(nil, 100); lowered {
		t.Fatal("an empty body was changed")
	}
	if _, _, err := LimitElasticsearchSearch([]byte(`[1]`), 100); err == nil {
		t.Fatal("a non-object search body was accepted")
	}
}

func TestLimitElasticsearchSearchQuery(t *testing.T) {
	if query, lowered, err := LimitElasticsearchSearchQuery("q=name:lamp&size=900", 100); err != nil || !lowered || !strings.Contains(query, "size=100") || !strings.Contains(query, "q=name") {
		t.Fatalf("query = %q, %v", query, lowered)
	}
	if _, lowered, err := LimitElasticsearchSearchQuery("q=x", 100); err != nil || lowered {
		t.Fatal("a query without size was changed")
	}
}

func TestLimitElasticsearchSearchSourceQuery(t *testing.T) {
	for _, source := range []string{`{}`, `{"size":50,"query":{"term":{"name":"Ada"}}}`} {
		query := url.Values{"source": {source}, "source_content_type": {"application/json"}}.Encode()
		got, lowered, err := LimitElasticsearchSearchQuery(query, 1)
		values, _ := url.ParseQuery(got)
		if err != nil || !lowered || !strings.Contains(values.Get("source"), `"size":1`) {
			t.Fatalf("source escaped cap: %s, %v, %v", got, lowered, err)
		}
	}
}

func TestLimitElasticsearchSearchCapsTheDefaultSize(t *testing.T) {
	for _, body := range []string{"", `{}`, `{"query":{"match_all":{}}}`} {
		capped, lowered, err := LimitElasticsearchSearch([]byte(body), 1)
		if err != nil || !lowered || !strings.Contains(string(capped), `"size":1`) {
			t.Fatalf("default search escaped cap: %s -> %s, %v, %v", body, capped, lowered, err)
		}
	}
	if body, lowered, err := LimitElasticsearchSearch([]byte(`{"size":0}`), 1); err != nil || lowered || string(body) != `{"size":0}` {
		t.Fatalf("aggregation-only search was changed: %s, %v, %v", body, lowered, err)
	}
}
