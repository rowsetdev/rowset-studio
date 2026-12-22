package engine

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func rawDocs(t *testing.T, docs ...bson.D) func() (bson.Raw, bool, error) {
	t.Helper()
	raws := make([]bson.Raw, len(docs))
	for index, doc := range docs {
		raw, err := bson.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		raws[index] = raw
	}
	return func() (bson.Raw, bool, error) {
		if len(raws) == 0 {
			return nil, false, nil
		}
		next := raws[0]
		raws = raws[1:]
		return next, true, nil
	}
}

func exportFixture(t *testing.T) func() (bson.Raw, bool, error) {
	id, _ := bson.ObjectIDFromHex("507f1f77bcf86cd799439011")
	when := time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC)
	return rawDocs(t,
		bson.D{{Key: "_id", Value: id}, {Key: "name", Value: "Ada, \"the first\""}, {Key: "n", Value: int64(9007199254740993)}},
		bson.D{{Key: "_id", Value: 2}, {Key: "tags", Value: bson.A{"a", "b"}}, {Key: "at", Value: bson.DateTime(when.UnixMilli())}, {Key: "nested", Value: bson.D{{Key: "x", Value: 1.5}}}, {Key: "gone", Value: nil}},
	)
}

func TestMongoExportCSVHasEveryFieldInFirstSeenOrder(t *testing.T) {
	var out bytes.Buffer
	count, truncated, err := writeMongoCSV(&out, exportFixture(t), 0)
	if err != nil || count != 2 || truncated {
		t.Fatalf("count=%d truncated=%v err=%v", count, truncated, err)
	}
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(out.String(), "\ufeff"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"_id", "name", "n", "tags", "at", "nested", "gone"},
		{"507f1f77bcf86cd799439011", `Ada, "the first"`, "9007199254740993", "", "", "", ""},
		{"2", "", "", `["a","b"]`, "2026-12-22T03:00:00Z", `{"x":1.5}`, ""},
	}
	if len(records) != len(want) {
		t.Fatalf("records=%q", records)
	}
	for row := range want {
		if strings.Join(records[row], "|") != strings.Join(want[row], "|") {
			t.Fatalf("row %d = %q, want %q", row, records[row], want[row])
		}
	}
}

func TestMongoExportJSONIsAnArrayOfExtendedJSON(t *testing.T) {
	var out bytes.Buffer
	count, truncated, err := writeMongoJSON(&out, exportFixture(t), 0)
	if err != nil || count != 2 || truncated {
		t.Fatalf("count=%d truncated=%v err=%v", count, truncated, err)
	}
	var docs []map[string]any
	if err := json.Unmarshal(out.Bytes(), &docs); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(docs) != 2 || !strings.Contains(out.String(), `{"$oid":"507f1f77bcf86cd799439011"}`) || !strings.Contains(out.String(), `"$date"`) {
		t.Fatalf("export lost BSON types:\n%s", out.String())
	}
	var empty bytes.Buffer
	if count, _, err := writeMongoJSON(&empty, rawDocs(t), 0); err != nil || count != 0 || strings.TrimSpace(empty.String()) != "[\n]" {
		t.Fatalf("empty export %q count=%d err=%v", empty.String(), count, err)
	}
}

func TestMongoExportStopsAtTheLimit(t *testing.T) {
	for _, format := range []string{"json", "csv"} {
		var out bytes.Buffer
		write := writeMongoJSON
		if format == "csv" {
			write = writeMongoCSV
		}
		count, truncated, err := write(&out, exportFixture(t), 1)
		if err != nil || count != 1 || !truncated {
			t.Fatalf("%s: count=%d truncated=%v err=%v", format, count, truncated, err)
		}
		if strings.Contains(out.String(), "tags") {
			t.Fatalf("%s wrote past the limit:\n%s", format, out.String())
		}
	}
}
