package engine

import (
	"slices"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func TestElasticsearchQueryNarrows(t *testing.T) {
	for _, test := range []struct {
		query, body string
		narrows     bool
	}{
		{"", ``, false},
		{"", `{"query":{}}`, false},
		{"", `{"query":{"match_all":{"boost":2}}}`, false},
		{"", `{"query":{"bool":{}}}`, false},
		{"", `{"query":{"bool":{"must":[{"match_all":{}}]}}}`, false},
		{"", `{"query":{"bool":{"filter":{"exists":{"field":"_id"}}}}}`, false},
		{"", `{"query":{"bool":{"should":[{"term":{"a":1}},{"match_all":{}}]}}}`, false},
		{"", `{"query":{"bool":{"must":{"match_all":{}},"should":[{"term":{"a":1}}]}}}`, false},
		{"", `{"query":{"bool":{"must_not":[{"match_none":{}}]}}}`, false},
		{"", `{"query":{"constant_score":{"filter":{"match_all":{}}}}}`, false},
		{"", `{"query":{"function_score":{}}}`, false},
		{"", `{"query":{"dis_max":{"queries":[{"match_all":{}}]}}}`, false},
		{"", `{"query":{"query_string":{"query":"*"}}}`, false},
		{"", `{"query":{"simple_query_string":{"query":" *:* "}}}`, false},
		{"", `{"query":{"wildcard":{"_id":{"value":"*"}}}}`, false},
		{"", `{"query":{"wrapper":{"query":"eyJtYXRjaF9hbGwiOnt9fQ=="}}}`, false},
		{"", `{"query":{"script":{"script":"return true;"}}}`, false},
		{"q=*", `{"query":{"term":{"a":1}}}`, false},
		{"q=%2A%3A%2A", ``, false},
		{"q=name:lamp", ``, true},
		{"refresh=true", `{"query":{"term":{"a":1}}}`, true},
		{"", `{"query":{"bool":{"filter":[{"range":{"at":{"lt":"now-1d"}}}]}}}`, true},
		{"", `{"query":{"bool":{"should":[{"term":{"a":1}},{"term":{"a":2}}]}}}`, true},
		{"", `{"query":{"bool":{"must_not":[{"term":{"a":1}}]}}}`, true},
		{"", `{"query":{"bool":{"must":{"match_all":{}},"should":[{"term":{"a":1}}],"minimum_should_match":1}}}`, true},
		{"", `{"query":{"exists":{"field":"email"}}}`, true},
		{"", `{"query":{"wildcard":{"name":"la*"}}}`, true},
		{"", `{"query":{"ids":{"values":["1"]}}}`, true},
	} {
		if got := elasticsearchRequestNarrows(test.query, []byte(test.body)); got != test.narrows {
			t.Errorf("?%s %s: narrows = %v", test.query, test.body, got)
		}
	}
}

func TestElasticsearchNames(t *testing.T) {
	for _, test := range []struct {
		method, path, body string
		names              []string
	}{
		{"GET", "/orders/_search", ``, []string{"orders"}},
		{"GET", "/%6frders,secret/_search", ``, []string{"orders", "secret"}},
		{"GET", "/_search", ``, []string{"*"}},
		{"GET", "/_search?index=secret", ``, []string{"secret", "*"}},
		{"GET", "/_all/_search", ``, []string{"*"}},
		{"POST", "/orders/_mget", `{"docs":[{"_index":"secret","_id":"1"}]}`, []string{"orders", "secret"}},
		{"POST", "/orders/_bulk", "{\"delete\":{\"_index\":\"secret\",\"_id\":\"1\"}}\n", []string{"orders", "secret"}},
		{"POST", "/_msearch", "{\"index\":\"a\"}\n{}\n{}\n{}\n", []string{"a", "*"}},
		{"POST", "/_aliases", `{"actions":[{"add":{"index":"secret","alias":"open"}}]}`, []string{"secret"}},
		{"POST", "/orders/_search", `{"query":{"terms":{"a":{"index":"secret","id":"1","path":"b"}}}}`, []string{"orders", "secret"}},
		{"POST", "/orders/_doc", `{"index":"secret"}`, []string{"orders"}},
		{"POST", "/secret/_clone/copy", ``, []string{"secret", "copy"}},
		{"GET", "/%3Clogs-%7Bnow%2Fd%7D%3E/_search", ``, []string{"logs-*"}},
		{"GET", "/_cat/indices", ``, nil},
	} {
		got, err := ParseElasticsearchRequest(test.method, test.path, []byte(test.body))
		if err != nil || !slices.Equal(got.Names, test.names) {
			t.Errorf("%s %s: names = %q, %v; want %q", test.method, test.path, got.Names, err, test.names)
		}
	}
	for query, want := range map[string]string{
		`SELECT count(*) FROM \"secret\"`: "secret", `FROM orders, secret | LIMIT 5`: "secret", `SELECT * FROM \"*\"`: "*",
	} {
		got, err := ParseElasticsearchRequest("POST", "/_sql", []byte(`{"query":"`+query+`"}`))
		if err != nil || !slices.Contains(got.Names, want) {
			t.Errorf("%s: names = %q, %v", query, got.Names, err)
		}
	}
	if got, _ := ParseElasticsearchRequest("POST", "/_sql", []byte(`{"query":"SELECT * FROM orders"}`)); slices.Contains(got.Names, "*") {
		t.Errorf("SELECT * counted as every index: %q", got.Names)
	}
	if _, err := ParseElasticsearchRequest("PUT", "/%5Fcluster/settings", nil); err == nil {
		t.Error("an escaped cluster endpoint was accepted")
	}
}

func TestElasticsearchBulkKind(t *testing.T) {
	for body, kind := range map[string]sqlguard.Kind{
		"{\"index\":{}}\n{\"delete\":1}\n":                          sqlguard.Update,
		"{\"index\":{}}\n{\"a\":1}\n{\"delete\":{\"_id\":\"1\"}}\n": sqlguard.Delete,
	} {
		if got := elasticsearchBulkKind([]byte(body)); got != kind {
			t.Errorf("%q = %v, want %v", body, got, kind)
		}
	}
}
