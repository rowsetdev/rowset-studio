package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMongoShellRoutesNativeCommandsAndPreservesBSON(t *testing.T) {
	for _, test := range []struct{ source, path, contains string }{
		{`db.orders.find({status: 'paid', total: {$gte: 100}}, {total: 1}).sort({total: -1}).skip(2).limit(5)`, "/documents/find", `"sort":{"total":-1}`},
		{`db.getCollection('order-items').find({_id: ObjectId('507f1f77bcf86cd799439011'), external_id: NumberLong('9007199254740993')})`, "/documents/find", `"$numberLong":"9007199254740993"`},
		{`db.orders.aggregate([{$match:{status:'paid'}},{$group:{_id:'$status',total:{$sum:'$total'}}}])`, "/documents/aggregate", `"$match":{"status":"paid"}`},
		{`db.orders.insertOne({name:'Ayşe',total:NumberDecimal('123456789.1234')})`, "/documents/insert", `"$numberDecimal":"123456789.1234"`},
		{`db.orders.updateOne({_id:101},{$set:{status:'paid'}})`, "/documents/update", `"$set":{"status":"paid"}`},
		{`db.orders.deleteOne({_id:101});`, "/documents/delete", `"filter":{"_id":101}`},
	} {
		t.Run(test.path+test.contains, func(t *testing.T) {
			path, input, err := parseMongoShell(test.source)
			raw, _ := json.Marshal(input)
			if err != nil || path != test.path || !strings.Contains(string(raw), test.contains) {
				t.Fatalf("%s %s %v", path, raw, err)
			}
		})
	}
	for _, source := range []string{
		`db.orders.find({}).drop()`, `db.orders.find({x: process.exit()})`, `db.orders.find({}); db.dropDatabase()`,
	} {
		if _, _, err := parseMongoShell(source); err == nil {
			t.Fatalf("unsupported syntax accepted: %s", source)
		}
	}
}

func TestMongoNativeQueryUsesGovernedCoreEndpoint(t *testing.T) {
	s := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/connections/m/documents/find" {
			t.Fatal(r.URL)
		}
		var input struct {
			Collection, Database string
			Filter               json.RawMessage
			Limit                int
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		if input.Collection != "orders" || input.Database != "sales" || string(input.Filter) != `{"status":"paid"}` || input.Limit != 1 {
			t.Fatalf("%+v", input)
		}
		return shellTestResponse(200, `{"documents":[{"status":"paid"}],"durationMs":2}`), nil
	})}}
	result, err := s.query(context.Background(), cliConnection{ID: "m", Engine: "mongodb"}, "sales", `db.orders.findOne({status:'paid'})`, 100)
	if err != nil || result.RowCount != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if !shellInputComplete("mongodb", `db.orders.find({status:'paid'})`) || shellInputComplete("mongodb", `db.orders.find({`) {
		t.Fatal("MongoDB multiline detection")
	}
}
