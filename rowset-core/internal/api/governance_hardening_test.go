package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/policy"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func TestCustomPoliciesSeeEveryKindInAScript(t *testing.T) {
	for _, test := range []struct {
		sql, kind, config string
		denied            bool
		limit             int
	}{
		{"UPDATE a SET x=1 WHERE id=1; DELETE FROM b WHERE id=2", "deny_statement", "delete", true, 0},
		{"DELETE FROM b WHERE id=2; UPDATE a SET x=1 WHERE id=1", "deny_statement", "update", true, 0},
		{"CREATE TABLE a(id int); DELETE FROM b WHERE id=2", "deny_statement", "delete", true, 0},
		{"SELECT 1; UPDATE a SET x=1 WHERE id=1", "deny_statement", "select", true, 0},
		{"SELECT 1; UPDATE a SET x=1 WHERE id=1", "limit_rows", "2", false, 2},
		{"UPDATE a SET x=1 WHERE id=1; SELECT 1", "limit_rows", "2", false, 2},
		{"SELECT 1; SELECT 2", "deny_statement", "delete", false, 0},
	} {
		t.Run(test.sql+"/"+test.kind, func(t *testing.T) {
			s, identity := personalServer(t)
			rule := domain.CustomPolicy{ID: "rule", OrgID: identity.OrgID, Name: "script rule", Kind: test.kind, Config: test.config, Enabled: true}
			if err := s.store.CreateCustomPolicy(t.Context(), rule); err != nil {
				t.Fatal(err)
			}
			info, err := sqlguard.ParseDialect(sqlguard.DialectMSSQL, test.sql)
			if err != nil {
				t.Fatal(err)
			}
			decision, limit, err := s.applyCustomPolicies(personalRequest(identity, ""), identity, domain.Connection{}, info, policy.Decision{Effect: policy.Allow}, 0)
			if err != nil || (decision.Effect == policy.Deny) != test.denied || limit != test.limit {
				t.Fatalf("decision=%+v limit=%d error=%v", decision, limit, err)
			}
		})
	}
}

func TestMongoAggregateAndExplainObeyUnfilteredReadPolicy(t *testing.T) {
	s, identity := personalServer(t)
	saveMongoConnection(t, s, identity, "mongo")
	if err := s.store.SetPolicyOverride(t.Context(), "select-rule", identity.OrgID, "deny_select_without_where", true, nil); err != nil {
		t.Fatal(err)
	}
	for _, pipeline := range []string{
		`[{"$limit":1}]`,
		`[{"$match":{}}]`,
		`[{"$match":{"_id":{"$exists":true}}}]`,
		`[{"$facet":{"narrow":[{"$match":{"name":"Ada"}}],"all":[{"$limit":5}]}}]`,
	} {
		for _, handler := range []func(http.ResponseWriter, *http.Request){s.mongoAggregate, s.mongoExplain} {
			w := httptest.NewRecorder()
			r := personalRequest(identity, `{"collection":"docs","pipeline":`+pipeline+`}`)
			r.SetPathValue("id", "mongo")
			handler(w, r)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "deny_select_without_where") {
				t.Fatalf("%s: %d %s", pipeline, w.Code, w.Body.String())
			}
		}
	}
	for _, raw := range []string{`[{"$match":{"name":"Ada"}}]`, `[{"$match":{"name":{"$in":[]}}},{"$count":"count"}]`} {
		pipeline, err := engine.ValidateMongoPipeline(json.RawMessage(raw))
		if err != nil || !mongoPipelineHasPredicate(pipeline) {
			t.Fatalf("effective match was missed: %s, %v", raw, err)
		}
	}
}

func TestElasticsearchBulkObeysEveryStatementRule(t *testing.T) {
	for _, kind := range []string{"update", "delete", "insert"} {
		t.Run(kind, func(t *testing.T) {
			s, identity := personalServer(t)
			if err := s.store.CreateConnection(t.Context(), domain.Connection{ID: "es", OrgID: identity.OrgID, Name: "ES", Engine: "elasticsearch", Host: "127.0.0.1", Port: 1}); err != nil {
				t.Fatal(err)
			}
			if err := s.store.CreateCustomPolicy(t.Context(), domain.CustomPolicy{ID: "bulk-rule", OrgID: identity.OrgID, Name: "block bulk kind", Kind: "deny_statement", Config: kind, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(map[string]any{"method": "POST", "path": "/orders/_bulk", "text": "{\"delete\":{\"_id\":\"1\"}}\n{\"index\":{\"_id\":\"2\"}}\n{\"value\":1}\n{\"create\":{\"_id\":\"3\"}}\n{\"value\":2}\n"})
			w := httptest.NewRecorder()
			r := personalRequest(identity, string(body))
			r.SetPathValue("id", "es")
			s.elasticsearchRequest(w, r)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "block bulk kind") {
				t.Fatalf("%s rule missed a bulk action: %d %s", kind, w.Code, w.Body.String())
			}
		})
	}
}

func TestRedisCrossDatabaseCommandsObeySchemaPolicies(t *testing.T) {
	for _, test := range []struct {
		name, database, body string
	}{
		{"copy destination", "0", `{"args":["COPY","source","target","DB","1","REPLACE"]}`},
		{"copy normalized destination", "0", `{"args":["COPY","source","target","DB","01"]}`},
		{"flush all", "0", `{"args":["FLUSHALL"]}`},
		{"normalized selected database", "01", `{"args":["GET","secret"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, identity := personalServer(t)
			connection := domain.Connection{ID: "redis", OrgID: identity.OrgID, Name: "Redis", Engine: "redis", Host: "127.0.0.1", Port: 1, Database: test.database}
			if err := s.store.CreateConnection(t.Context(), connection); err != nil {
				t.Fatal(err)
			}
			if err := s.store.SetPolicyOverride(t.Context(), "delete-rule", identity.OrgID, "deny_delete_without_where", false, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.store.CreateCustomPolicy(t.Context(), domain.CustomPolicy{ID: "schema-rule", OrgID: identity.OrgID, Name: "protect DB 1", Kind: "deny_schema", Config: "1", Enabled: true}); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			r := personalRequest(identity, test.body)
			r.SetPathValue("id", connection.ID)
			s.redisCommand(w, r)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "protect DB 1") {
				t.Fatalf("%s: %d %s", test.body, w.Code, w.Body.String())
			}
		})
	}
}
