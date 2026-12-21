package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestMongoDisplayPreservesBSONTypesOrderAndEscapesControls(t *testing.T) {
	raw := json.RawMessage(`{"_id":{"$oid":"507f1f77bcf86cd799439011"},"z":"Ayşe's\ncity\u001b[31m","a":{"$numberLong":"9007199254740993"},"when":{"$date":{"$numberLong":"0"}},"money":{"$numberDecimal":"123.40"},"nested":{"display name":true}}`)
	text, err := mongoDisplayDocuments([]json.RawMessage{raw}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ObjectId('507f1f77bcf86cd799439011')", "Long('9007199254740993')", "ISODate('1970-01-01T00:00:00.000Z')", "Decimal128('123.40')", `Ayşe\'s\ncity\x1b[31m`, "'display name': true"} {
		if !strings.Contains(text, want) {
			t.Fatal(want, text)
		}
	}
	if strings.Contains(text, "\x1b") || strings.Contains(text, "$numberLong") || strings.Index(text, "z:") > strings.Index(text, "a:") {
		t.Fatal("lost type, order, or terminal escaping", text)
	}
	single, err := mongoDisplayDocuments([]json.RawMessage{raw}, true)
	if err != nil || !strings.HasPrefix(single, "{\n") {
		t.Fatal(single, err)
	}
	for _, test := range []struct {
		single bool
		want   string
	}{{false, "[]\n"}, {true, "null\n"}} {
		text, err := mongoDisplayDocuments(nil, test.single)
		if err != nil || text != test.want {
			t.Fatal(text, err)
		}
	}
}

func TestMongoQueryUsesNativeDisplayWithoutChangingMachineRows(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/insert") {
			return shellTestResponse(200, `{"id":{"$oid":"507f1f77bcf86cd799439011"}}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/update") {
			return shellTestResponse(200, `{"matchedCount":1,"modifiedCount":1}`), nil
		}
		return shellTestResponse(200, `{"documents":[{"_id":{"$numberInt":"1"},"name":"Ayşe"}]}`), nil
	})}}
	connection := cliConnection{ID: "db", Engine: "mongodb"}
	for _, test := range []struct{ source, want string }{
		{`db.people.find({})`, "[\n"},
		{`db.people.findOne({})`, "{\n"},
		{`db.people.insertOne({name:'Ayşe'})`, "acknowledged: true"},
		{`db.people.updateOne({_id:1},{$set:{name:'Ayşe'}})`, "matchedCount: 1"},
	} {
		result, err := session.query(context.Background(), connection, "demo", test.source, 100)
		if err != nil || !strings.Contains(result.displayText, test.want) {
			t.Fatal(test, result.displayText, err)
		}
		encoded, _ := json.Marshal(result)
		if strings.Contains(string(encoded), "displayText") || strings.Contains(string(encoded), "ObjectId(") {
			t.Fatal("native rendering leaked into machine JSON", string(encoded))
		}
	}
	result, err := session.query(context.Background(), connection, "demo", `db.people.find({})`, 100)
	if err != nil || !strings.Contains(result.displayText, "_id: 1") || len(result.completionFields) != 2 {
		t.Fatal(result, err)
	}
}

func TestMongoMetadataDisplayMatchesNativeCommandShape(t *testing.T) {
	result := cliResult{Rows: [][]any{{"demo", "orders", "table"}, {"demo", "customers", "table"}}}
	mongoMetadataDisplay("show collections", &result)
	if result.displayText != "orders\ncustomers\n" {
		t.Fatal(result.displayText)
	}
	mongoMetadataDisplay("db.getcollectionnames()", &result)
	if result.displayText != "[ 'orders', 'customers' ]\n" {
		t.Fatal(result.displayText)
	}
}
