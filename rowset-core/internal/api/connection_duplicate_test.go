package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

func TestDuplicateConnectionKeepsSecretsAndRules(t *testing.T) {
	s, identity := personalServer(t)
	form := map[string]any{
		"name": "Shop", "engine": "postgres", "host": "db.example.com", "port": 5432, "database": "shop", "environment": "prod",
		"connectionUsername": "app", "password": "stored-secret", "tlsMode": "disable", "readOnly": true,
		"sshHost": "bastion.example.com", "sshPort": 22, "sshUser": "ops", "sshAuthMethod": "password", "sshPassword": "ssh-secret",
		"sshKnownHost": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJ1Q1v1m3l1mC0bJt0Yk0m0m3xkq0Yb1G1mK0d3n5Q2x",
	}
	call := func(handler http.HandlerFunc, connectionID string, input map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(input)
		r := personalRequest(identity, string(body))
		r.SetPathValue("id", connectionID)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	created := call(s.createConnection, "", form)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var original struct {
		ID    string           `json:"id"`
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &original); err != nil {
		t.Fatal(err)
	}
	rule := domain.CustomPolicy{ID: id.New(), OrgID: identity.OrgID, Name: "no salaries", Kind: "deny_table", Config: "salaries", ConnectionID: &original.ID, Enabled: true, CreatedAt: store.NowString()}
	if err := s.store.CreateCustomPolicy(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	limit := "50"
	if err := s.store.SetPolicyOverride(t.Context(), id.New(), identity.OrgID, scopedPolicyKey("max_rows", &original.ID, nil), true, &limit); err != nil {
		t.Fatal(err)
	}

	// What the form sends: the secrets blank or absent, the nodes with the
	// original's ids.
	form["password"] = ""
	delete(form, "sshPassword")
	form["nodes"] = []map[string]any{{"id": original.Nodes[0]["id"], "name": "node-1", "host": "db.example.com", "port": 5432}}
	if w := call(s.duplicateConnection, original.ID, form); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "already exists") {
		t.Fatalf("same name: %d %s", w.Code, w.Body.String())
	}
	form["name"], form["database"] = "Shop copy", "shop_reports"
	copied := call(s.duplicateConnection, original.ID, form)
	if copied.Code != http.StatusCreated {
		t.Fatalf("duplicate: %d %s", copied.Code, copied.Body.String())
	}
	if text := copied.Body.String(); strings.Contains(text, "stored-secret") || strings.Contains(text, "ssh-secret") {
		t.Fatal("a stored secret reached the response")
	}
	var duplicate struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(copied.Body.Bytes(), &duplicate); err != nil || duplicate.ID == "" || duplicate.ID == original.ID {
		t.Fatalf("id %q, %v", duplicate.ID, err)
	}

	// The copy has its own secrets: deleting the original leaves it working.
	if w := call(s.deleteConnection, original.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	saved, err := s.store.Connection(t.Context(), duplicate.ID)
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.engineConnection(personalRequest(identity, ""), saved, "")
	if err != nil || target.Password != "stored-secret" || target.SSH.Password != "ssh-secret" || target.Database != "shop_reports" || !target.ReadOnly {
		t.Fatalf("copy: %v, database %q, read-only %t", err, target.Database, target.ReadOnly)
	}

	rules, err := s.store.ListCustomPolicies(t.Context(), identity.OrgID)
	if err != nil || len(rules) != 1 || rules[0].ConnectionID == nil || *rules[0].ConnectionID != duplicate.ID || rules[0].Config != "salaries" {
		t.Fatalf("rules: %#v %v", rules, err)
	}
	overrides, _ := s.store.ListPolicyOverrides(t.Context(), identity.OrgID)
	found := false
	for _, item := range overrides {
		found = found || item.Key == "max_rows@"+duplicate.ID && item.Config != nil && *item.Config == "50"
	}
	if !found {
		t.Fatalf("overrides: %#v", overrides)
	}
	if w := call(s.duplicateConnection, "missing", form); w.Code != http.StatusNotFound {
		t.Fatalf("unknown connection: %d", w.Code)
	}
}

func TestMongoSRVAddressIsOnlyForMongoDB(t *testing.T) {
	input := connectionInput{Name: "atlas", Engine: "mongodb", Host: "MONGODB+SRV://cluster0.abcde.mongodb.net/", Port: 1, Nodes: &[]nodeInput{{Name: "node-1", Host: "mongodb+srv://cluster0.abcde.mongodb.net", Port: 5}}}
	connection, nodes, message := normalizeConnectionInput(input, nil, "org")
	if message != "" || connection.Host != "mongodb+srv://cluster0.abcde.mongodb.net" || connection.Port != 27017 || nodes[0].Host != connection.Host || nodes[0].Port != 27017 {
		t.Fatalf("%q %#v %#v", message, connection, nodes)
	}
	input.Engine, input.Nodes = "postgres", nil
	if _, _, message = normalizeConnectionInput(input, nil, "org"); !strings.Contains(message, "MongoDB connection") {
		t.Fatalf("postgres: %q", message)
	}
	input.Engine, input.Host = "mongodb", "mongodb+srv://u:p@cluster0.abcde.mongodb.net"
	if _, _, message = normalizeConnectionInput(input, nil, "org"); !strings.Contains(message, "without credentials") {
		t.Fatalf("credentials in the host: %q", message)
	}
}
