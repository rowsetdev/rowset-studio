package engine

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// MapScan read a NULL int as 0 and a NULL text as "", so the grid, exports
// and row backups showed missing values as data.
func TestLiveCassandraKeepsNullsTuplesAndRepeatedColumns(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_CASSANDRA_HOST")
	if host == "" {
		t.Skip("cassandra test server not configured")
	}
	port := 9042
	if v := os.Getenv("ROWSET_TEST_CASSANDRA_PORT"); v != "" {
		var err error
		if port, err = parsePort(v); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := Connection{ID: "cassandra", Engine: "cassandra", Host: host, Port: port, TLS: TLSSettings{Mode: TLSDisable}}
	manager := NewManager()
	run := func(query string) Result {
		t.Helper()
		result, err := manager.CassandraQuery(ctx, c, CassandraQueryInput{Keyspace: "rowset_probe", Query: query, Limit: 10})
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return result
	}
	createProbeKeyspace(ctx, t, manager, c)
	run("DROP TABLE IF EXISTS rowset_probe.nullable_probe")
	run("CREATE TABLE rowset_probe.nullable_probe (id int PRIMARY KEY, qty int, label text, pair frozen<tuple<int, text>>)")
	t.Cleanup(func() {
		_, _ = manager.CassandraQuery(context.Background(), c, CassandraQueryInput{Keyspace: "rowset_probe", Query: "DROP TABLE IF EXISTS rowset_probe.nullable_probe", Limit: 1})
	})
	run("INSERT INTO nullable_probe (id, qty, label, pair) VALUES (1, 0, '', (7, 'x'))")
	run("INSERT INTO nullable_probe (id) VALUES (2)")

	got := run("SELECT id, qty, label, pair, id FROM nullable_probe WHERE id IN (1, 2)").Rows
	want := [][]any{{1, 0, "", []any{7, "x"}, 1}, {2, nil, nil, nil, 2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows = %#v, want %#v", got, want)
	}

	_, raw, _, err := manager.CassandraSelectRaw(ctx, c, "rowset_probe", "SELECT qty, label FROM nullable_probe WHERE id = 2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1 || raw[0][0].Kind != "null" || raw[0][1].Kind != "null" {
		t.Fatalf("backup capture of NULLs = %#v", raw)
	}
}

func TestLiveCassandraDefinitionKeepsFrozenStaticAndIndexes(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_CASSANDRA_HOST")
	if host == "" {
		t.Skip("cassandra test server not configured")
	}
	port, err := parsePort(os.Getenv("ROWSET_TEST_CASSANDRA_PORT"))
	if err != nil {
		port = 9042
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := Connection{ID: "cassandra", Engine: "cassandra", Host: host, Port: port, TLS: TLSSettings{Mode: TLSDisable}}
	manager := NewManager()
	createProbeKeyspace(ctx, t, manager, c)
	for _, query := range []string{
		"DROP TABLE IF EXISTS rowset_probe.ddl_shape",
		"CREATE TABLE rowset_probe.ddl_shape (pk int, ck int, owner text STATIC, tags frozen<list<text>>, scores map<text, int>, PRIMARY KEY (pk, ck)) WITH CLUSTERING ORDER BY (ck DESC)",
		"CREATE INDEX ddl_shape_tags ON rowset_probe.ddl_shape (full(tags))",
		"CREATE INDEX ddl_shape_scores ON rowset_probe.ddl_shape (keys(scores))",
	} {
		if _, err := manager.CassandraQuery(ctx, c, CassandraQueryInput{Keyspace: "rowset_probe", Query: query, Limit: 1}); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	t.Cleanup(func() {
		_, _ = manager.CassandraQuery(context.Background(), c, CassandraQueryInput{Keyspace: "rowset_probe", Query: "DROP TABLE IF EXISTS rowset_probe.ddl_shape", Limit: 1})
	})
	ddl, err := cassandraDDL(ctx, c, "table", "rowset_probe", "ddl_shape")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"owner" text STATIC`,
		`"tags" frozen<list<text>>`,
		`"scores" map<text, int>`,
		`WITH CLUSTERING ORDER BY ("ck" DESC);`,
		`CREATE INDEX "ddl_shape_tags" ON "rowset_probe"."ddl_shape" (full(tags));`,
		`CREATE INDEX "ddl_shape_scores" ON "rowset_probe"."ddl_shape" (keys(scores));`,
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("definition misses %q:\n%s", want, ddl)
		}
	}
	// The definition must run as written.
	for _, statement := range strings.Split(strings.ReplaceAll(ddl, "ddl_shape", "ddl_shape_copy"), ";") {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if _, err := manager.CassandraQuery(ctx, c, CassandraQueryInput{Keyspace: "rowset_probe", Query: statement, Limit: 1}); err != nil {
			t.Fatalf("re-running the definition: %s: %v", statement, err)
		}
	}
	_, _ = manager.CassandraQuery(ctx, c, CassandraQueryInput{Keyspace: "rowset_probe", Query: "DROP TABLE rowset_probe.ddl_shape_copy", Limit: 1})
}

func TestLiveCassandraNamesAMissingKeyspace(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_CASSANDRA_HOST")
	if host == "" {
		t.Skip("cassandra test server not configured")
	}
	port, err := parsePort(os.Getenv("ROWSET_TEST_CASSANDRA_PORT"))
	if err != nil {
		port = 9042
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := Connection{ID: "cassandra", Engine: "cassandra", Host: host, Port: port, TLS: TLSSettings{Mode: TLSDisable}}
	_, err = NewManager().CassandraQuery(ctx, c, CassandraQueryInput{Keyspace: "rowset_no_such_keyspace", Query: "SELECT now() FROM system.local", Limit: 1})
	if err == nil || !strings.Contains(err.Error(), `keyspace "rowset_no_such_keyspace" does not exist`) {
		t.Fatalf("error = %v", err)
	}
}

// TLS on (the default) against a node without TLS names the fix rather than
// the driver's "first record does not look like a TLS handshake".
func TestLiveCassandraNamesAServerWithoutTLS(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_CASSANDRA_HOST")
	if host == "" {
		t.Skip("cassandra test server not configured")
	}
	port, err := parsePort(os.Getenv("ROWSET_TEST_CASSANDRA_PORT"))
	if err != nil {
		port = 9042
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := Connection{ID: "cassandra-tls", Engine: "cassandra", Host: host, Port: port, TLS: TLSSettings{Mode: TLSVerifyFull}}
	_, err = NewManager().CassandraQuery(ctx, c, CassandraQueryInput{Query: "SELECT now() FROM system.local", Limit: 1})
	if err == nil || !strings.Contains(err.Error(), "set the connection's TLS mode to disable") {
		t.Fatalf("error = %v", err)
	}
}

// createProbeKeyspace works from the system keyspace: a session cannot open on
// a keyspace that does not exist yet.
func createProbeKeyspace(ctx context.Context, t *testing.T, manager *Manager, c Connection) {
	t.Helper()
	const query = "CREATE KEYSPACE IF NOT EXISTS rowset_probe WITH replication = {'class':'SimpleStrategy','replication_factor':1}"
	if _, err := manager.CassandraQuery(ctx, c, CassandraQueryInput{Keyspace: "system", Query: query, Limit: 1}); err != nil {
		t.Fatal(err)
	}
}
