package api

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func TestCassandraCQLExportUsesServerJSONAndEscapesLiteral(t *testing.T) {
	query := `SELECT JSON * FROM "CaseSpace"."People"`
	info, err := sqlguard.ParseCQL(query)
	if err != nil || info.Kind != sqlguard.Select || len(info.Tables) != 1 || !strings.EqualFold(info.Tables[0].Name, "People") {
		t.Fatalf("CQL export query must remain a governed SELECT: %+v, %v", info, err)
	}
	var out bytes.Buffer
	rows := [][]any{{`{"id":"3f06ec2e-8d20-4c2a-9d30-98e98eb2673c","name":"O'Reilly","tags":["a","b"]}`}}
	if err := writeCassandraCQL(&out, "CaseSpace", "People", rows, true); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, `INSERT INTO "CaseSpace"."People" JSON '{"id":"3f06ec2e-8d20-4c2a-9d30-98e98eb2673c","name":"O''Reilly","tags":["a","b"]}' DEFAULT UNSET;`) {
		t.Fatalf("wrong CQL export: %q", text)
	}
	if !strings.Contains(text, "Truncated at the configured row limit") || !strings.Contains(text, "TTL and write timestamps are not preserved") {
		t.Fatalf("missing export limits: %q", text)
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "INSERT INTO ") {
			continue
		}
		parsed, err := sqlguard.ParseCQL(line)
		if err != nil || parsed.Kind != sqlguard.Insert {
			t.Fatalf("exported statement cannot run through the CQL editor: %+v, %v", parsed, err)
		}
	}
}

func TestCassandraCQLExportRejectsInvalidRowsBeforeWriting(t *testing.T) {
	for _, row := range []any{`not json`, `[]`, `null`, 42} {
		var out bytes.Buffer
		if err := writeCassandraCQL(&out, "ks", "items", [][]any{{row}}, false); err == nil || out.Len() != 0 {
			t.Fatalf("row %#v produced %q, error %v", row, out.String(), err)
		}
	}
}

// A custom policy binds an export the same way it binds the query itself;
// the refusal comes before Rowset ever reaches the server.
func TestCassandraExportObeysCustomPolicies(t *testing.T) {
	s, identity := personalServer(t)
	if err := s.store.CreateConnection(t.Context(), domain.Connection{ID: "cql", OrgID: identity.OrgID, Name: "Cassandra", Engine: "cassandra", Host: "127.0.0.1", Port: 1, Database: "app", Environment: "development"}); err != nil {
		t.Fatal(err)
	}
	rule := domain.CustomPolicy{ID: "rule", OrgID: identity.OrgID, Name: "no salaries", Kind: "deny_table", Config: "salaries", Enabled: true, CreatedAt: store.NowString()}
	if err := s.store.CreateCustomPolicy(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"format":"csv","schema":"app","table":"salaries"}`, `{"format":"cql","schema":"app","table":"salaries"}`, `{"format":"json","schema":"app","sql":"SELECT * FROM app.salaries"}`} {
		w := importCall(t, s, identity, s.exportTable, "POST", "cql", "", body)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "no salaries") {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
}
