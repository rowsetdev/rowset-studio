package engine

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The definition of an index is the Dev Tools request that creates it, and
// it must run as written: no uuid, creation date or version in it.
func TestLiveElasticsearchDefinitionRecreatesTheIndex(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_ELASTICSEARCH_HOST")
	if host == "" {
		t.Skip("elasticsearch test server not configured")
	}
	port, err := parsePort(os.Getenv("ROWSET_TEST_ELASTICSEARCH_PORT"))
	if err != nil {
		port = 9200
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := Connection{ID: "es", Engine: "elasticsearch", Host: host, Port: port, TLS: TLSSettings{Mode: TLSDisable}}
	manager := NewManager()
	index := "rowset-ddl-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	send := func(method, path, body string) {
		t.Helper()
		request, err := ParseElasticsearchRequest(method, path, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		status, _, data, err := manager.ElasticsearchRequest(ctx, c, request)
		if err != nil || status >= 300 {
			t.Fatalf("%s %s: %d %s %v", method, path, status, data, err)
		}
	}
	send("PUT", "/"+index, `{"settings":{"number_of_shards":2,"number_of_replicas":0},"mappings":{"properties":{"name":{"type":"keyword"},"tags":{"type":"text"}}},"aliases":{"`+index+`-alias":{}}}`)
	defer func() { send("DELETE", "/"+index+"-copy", ""); send("DELETE", "/"+index, "") }()
	ddl, err := manager.ObjectDDL(ctx, c, "table", "", index)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PUT /" + index + "\n", `"number_of_shards": "2"`, `"name": {`, `"keyword"`, index + `-alias`} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("definition misses %q:\n%s", want, ddl)
		}
	}
	for _, generated := range []string{"uuid", "creation_date", "provided_name"} {
		if strings.Contains(ddl, generated) {
			t.Fatalf("definition keeps the generated %s:\n%s", generated, ddl)
		}
	}
	copied := strings.ReplaceAll(ddl, index, index+"-copy")
	line, body, _ := strings.Cut(copied, "\n")
	send("PUT", strings.TrimPrefix(line, "PUT "), body)
}
