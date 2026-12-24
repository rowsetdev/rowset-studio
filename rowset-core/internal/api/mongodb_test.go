package api

import (
	"encoding/json"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func TestMongoFilterPolicyPredicate(t *testing.T) {
	for _, tt := range []struct {
		filter     string
		restricted bool
	}{
		{`{}`, false},
		{`{"name":"sample"}`, true},
		{`{"$and":[{}, {"name":"sample"}]}`, true},
		{`{"$or":[{}, {"name":"sample"}]}`, false},
		{`{"$or":[{"name":"sample"}, {"count":{"$gt":5}}]}`, true},
		{`{"$expr":{"$eq":[1,1]}}`, false},
		{`{"$expr":{"$eq":[1,1]},"name":"sample"}`, true},
		{`{"$comment":"x"}`, false},
		{`{"_id":{"$exists":true}}`, false},
		{`{"_id":{"$exists":1}}`, false},
		{`{"_id":{"$exists":false}}`, true},
		{`{"email":{"$exists":true}}`, true},
		{`{"_id":{"$ne":null}}`, false},
		{`{"_id":{"$ne":5}}`, true},
		{`{"_id":{"$nin":[]}}`, false},
		{`{"name":{"$nin":[]}}`, false},
		{`{"name":{"$nin":["a"]}}`, true},
		{`{"name":{"$in":[]}}`, true},
		{`{"name":{"$ne":null}}`, true},
		{`{"name":null}`, true},
		{`{"zz":{"$not":{"$in":[]}}}`, false},
		{`{"zz":{"$not":{"$gt":3}}}`, true},
		{`{"_id":{"$gt":{"$minKey":1}}}`, false},
		{`{"_id":{"$gte":{"$minKey":1},"$lte":{"$maxKey":1}}}`, false},
		{`{"name":{"$regex":".*"}}`, false},
		{`{"name":{"$regex":"^a"}}`, true},
		{`{"$nor":[{"_id":null}]}`, false},
		{`{"$nor":[{"name":"sample"}]}`, true},
		{`{"$nor":[{"$expr":false}]}`, false},
		{`{"$or":[{"name":"sample"},{"_id":{"$exists":true}}]}`, false},
	} {
		filter, err := engine.ParseMongoFilter(json.RawMessage(tt.filter))
		if err != nil {
			t.Fatal(err)
		}
		if got := mongoFilterHasPredicate(filter); got != tt.restricted {
			t.Fatalf("%s: got %v", tt.filter, got)
		}
	}
	info, err := sqlguard.ParseDialect(sqlguard.DialectPostgres, `SELECT * FROM "db"."items" WHERE "__rowset_document_filter__" IS NOT NULL`)
	if err != nil || !info.HasWhere {
		t.Fatalf("Mongo predicate must survive SQL policy normalization: %v %v", info, err)
	}
}
