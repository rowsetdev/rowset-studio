package app

import (
	"encoding/json"
	"testing"
)

func TestMongoCountAndDistinctShowLikeMongosh(t *testing.T) {
	tests := []struct {
		method    string
		documents []string
		display   string
	}{
		{"countDocuments", []string{`{"count":{"$numberInt":"5"}}`}, "5\n"},
		{"countDocuments", nil, "0\n"},
		{"estimatedDocumentCount", []string{`{"count":{"$numberLong":"12000000000"}}`}, "Long('12000000000')\n"},
		{"distinct", []string{`{"values":["a","b"]}`}, "[ 'a', 'b' ]\n"},
		{"distinct", nil, "[]\n"},
	}
	for _, test := range tests {
		var documents []json.RawMessage
		for _, document := range test.documents {
			documents = append(documents, json.RawMessage(document))
		}
		display, _, ok := mongoScalarResult(test.method, documents)
		if !ok || display != test.display {
			t.Errorf("%s %v: %q, %v; want %q", test.method, test.documents, display, ok, test.display)
		}
	}
	if _, _, ok := mongoScalarResult("find", nil); ok {
		t.Error("find is not a scalar result")
	}
}

func TestMongoShellParsesManyWritesCountsAndDistinct(t *testing.T) {
	tests := map[string]string{
		`db.orders.updateMany({status:'new'},{$set:{status:'old'}})`: `/documents/update {"collection":"orders","filter":{"status":"new"},"many":true,"update":{"$set":{"status":"old"}}}`,
		`db.orders.deleteMany({status:'old'})`:                       `/documents/delete {"collection":"orders","filter":{"status":"old"},"many":true}`,
		`db.orders.countDocuments({paid:true})`:                      `/documents/aggregate {"collection":"orders","pipeline":[{"$match":{"paid":true}},{"$count":"count"}]}`,
		`db.orders.estimatedDocumentCount()`:                         `/documents/aggregate {"collection":"orders","pipeline":[{"$match":{}},{"$count":"count"}]}`,
		`db.orders.distinct('city.name', {paid:true})`:               `/documents/aggregate {"collection":"orders","pipeline":[{"$match":{"paid":true}},{"$group":{"_id":null,"values":{"$addToSet":"$city.name"}}},{"$project":{"_id":0,"values":1}}]}`,
	}
	for source, want := range tests {
		path, input, err := parseMongoShell(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		encoded, _ := json.Marshal(input)
		var compact map[string]any
		_ = json.Unmarshal(encoded, &compact)
		normalized, _ := json.Marshal(compact)
		if got := path + " " + string(normalized); got != want {
			t.Errorf("%s:\n got %s\nwant %s", source, got, want)
		}
	}
	if _, _, err := parseMongoShell(`db.orders.distinct('$where')`); err == nil {
		t.Error("an operator is not a field name")
	}
}

func TestRedisReplyTextLooksLikeRedisCli(t *testing.T) {
	tests := []struct {
		reply any
		want  string
	}{
		{"OK", "OK\n"},
		{"hello", "\"hello\"\n"},
		{nil, "(nil)\n"},
		{json.Number("3"), "(integer) 3\n"},
		{json.Number("2.5"), "(double) 2.5\n"},
		{[]any{}, "(empty array)\n"},
		{[]any{"a", []any{"b", json.Number("1")}}, "1) \"a\"\n2) 1) \"b\"\n   2) (integer) 1\n"},
		{map[string]any{"name": "ada", "age": "36"}, "1) \"age\"\n2) \"36\"\n3) \"name\"\n4) \"ada\"\n"},
	}
	for _, test := range tests {
		if got := redisReplyText(test.reply, ""); got != test.want {
			t.Errorf("%#v: %q, want %q", test.reply, got, test.want)
		}
	}
}
