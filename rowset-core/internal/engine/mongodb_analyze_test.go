package engine

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func mustRaw(t *testing.T, document bson.D) bson.Raw {
	t.Helper()
	data, err := bson.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestMongoAnalyzerSummarizesFieldsTypesAndPresence(t *testing.T) {
	analyzer := newMongoAnalyzer()
	analyzer.add(mustRaw(t, bson.D{
		{Key: "_id", Value: bson.NewObjectID()},
		{Key: "name", Value: "tea"},
		{Key: "price", Value: int32(3)},
		{Key: "address", Value: bson.D{{Key: "city", Value: "Izmir"}}},
		{Key: "tags", Value: bson.A{bson.D{{Key: "name", Value: "a"}}, bson.D{{Key: "name", Value: "b"}}}},
	}))
	analyzer.add(mustRaw(t, bson.D{
		{Key: "_id", Value: bson.NewObjectID()},
		{Key: "name", Value: nil},
		{Key: "price", Value: 3.5},
		{Key: "created", Value: bson.NewDateTimeFromTime(time.Unix(0, 0))},
	}))
	result := analyzer.result()
	if result.Sampled != 2 || result.Truncated {
		t.Fatalf("sampled=%d truncated=%v", result.Sampled, result.Truncated)
	}
	byPath := map[string]MongoFieldSummary{}
	var paths []string
	for _, field := range result.Fields {
		byPath[field.Path] = field
		paths = append(paths, field.Path)
	}
	if want := []string{"_id", "name", "price", "address", "address.city", "tags", "tags.name", "created"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	if got := byPath["_id"]; got.Count != 2 || !reflect.DeepEqual(got.Types, []MongoTypeCount{{"ObjectId", 2}}) {
		t.Fatalf("_id = %+v", got)
	}
	if got := byPath["price"].Types; !reflect.DeepEqual(got, []MongoTypeCount{{"Double", 1}, {"Int32", 1}}) {
		t.Fatalf("price types = %+v", got)
	}
	if got := byPath["name"].Types; !reflect.DeepEqual(got, []MongoTypeCount{{"Null", 1}, {"String", 1}}) {
		t.Fatalf("name types = %+v", got)
	}
	// Two array elements in one document still count once.
	if got := byPath["tags.name"]; got.Count != 1 || !reflect.DeepEqual(got.Types, []MongoTypeCount{{"String", 1}}) {
		t.Fatalf("tags.name = %+v", got)
	}
	if got := byPath["created"]; got.Count != 1 || got.Types[0].Type != "Date" {
		t.Fatalf("created = %+v", got)
	}
}

func TestMongoAnalyzerCapsDistinctFields(t *testing.T) {
	analyzer := newMongoAnalyzer()
	document := bson.D{}
	for i := 0; i < mongoAnalyzeMaxFields+5; i++ {
		document = append(document, bson.E{Key: fmt.Sprintf("f%d", i), Value: i})
	}
	analyzer.add(mustRaw(t, document))
	result := analyzer.result()
	if !result.Truncated || len(result.Fields) != mongoAnalyzeMaxFields {
		t.Fatalf("truncated=%v fields=%d", result.Truncated, len(result.Fields))
	}
}

func TestMongoAnalyzeSchemaRejectsSampleSize(t *testing.T) {
	if _, err := NewManager().MongoAnalyzeSchema(t.Context(), Connection{Engine: "mongodb"}, "c", 0); err == nil {
		t.Fatal("sample size 0 accepted")
	}
}
