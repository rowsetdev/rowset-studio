package engine

import (
	"context"
	"errors"
	"sort"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// MongoTypeCount is how many sampled documents hold a field with one BSON type.
type MongoTypeCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// MongoFieldSummary describes one field path seen in the sample: in how many
// documents it appears and with which types, most frequent type first.
type MongoFieldSummary struct {
	Path  string           `json:"path"`
	Count int              `json:"count"`
	Types []MongoTypeCount `json:"types"`
}

// MongoSchemaAnalysis is Compass's Schema tab: the shape of a collection
// inferred from a random sample, since a collection has no declared columns.
type MongoSchemaAnalysis struct {
	Sampled   int                 `json:"sampled"`
	Fields    []MongoFieldSummary `json:"fields"`
	Truncated bool                `json:"truncated"`
}

const (
	mongoAnalyzeMaxFields = 1000
	mongoAnalyzeMaxDepth  = 20
)

// MongoAnalyzeSchema samples up to sampleSize documents with $sample and
// summarizes their fields. Documents are folded in one by one, so memory
// grows with the number of distinct fields, not with the sample.
func (m *Manager) MongoAnalyzeSchema(ctx context.Context, connection Connection, collection string, sampleSize int) (MongoSchemaAnalysis, error) {
	if sampleSize < 1 || sampleSize > 10000 {
		return MongoSchemaAnalysis{}, errors.New("sample size must be between 1 and 10000")
	}
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return MongoSchemaAnalysis{}, err
	}
	defer cleanup()
	cursor, err := client.Database(connection.Database).Collection(collection).Aggregate(ctx, bson.A{bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: sampleSize}}}}})
	if err != nil {
		return MongoSchemaAnalysis{}, plainServerHint(connection, err)
	}
	defer cursor.Close(ctx)
	analyzer := newMongoAnalyzer()
	for cursor.Next(ctx) {
		analyzer.add(cursor.Current)
	}
	if err := cursor.Err(); err != nil {
		return MongoSchemaAnalysis{}, err
	}
	return analyzer.result(), nil
}

type mongoFieldStats struct {
	order int
	count int
	types map[string]int
}

type mongoAnalyzer struct {
	sampled   int
	fields    map[string]*mongoFieldStats
	truncated bool
}

func newMongoAnalyzer() *mongoAnalyzer {
	return &mongoAnalyzer{fields: map[string]*mongoFieldStats{}}
}

// add counts each path and each (path, type) at most once per document, so a
// field inside an array of 50 subdocuments still counts as one document.
func (a *mongoAnalyzer) add(document bson.Raw) {
	a.sampled++
	seen := map[string]map[string]bool{}
	a.walk(document, "", 0, seen)
	for path, types := range seen {
		stats := a.fields[path]
		stats.count++
		for name := range types {
			stats.types[name]++
		}
	}
}

func (a *mongoAnalyzer) walk(document bson.Raw, prefix string, depth int, seen map[string]map[string]bool) {
	elements, err := document.Elements()
	if err != nil {
		return
	}
	for _, element := range elements {
		path := element.Key()
		if prefix != "" {
			path = prefix + "." + path
		}
		a.record(path, element.Value(), depth, seen)
	}
}

func (a *mongoAnalyzer) record(path string, value bson.RawValue, depth int, seen map[string]map[string]bool) {
	if _, known := a.fields[path]; !known {
		if len(a.fields) >= mongoAnalyzeMaxFields {
			a.truncated = true
			return
		}
		a.fields[path] = &mongoFieldStats{order: len(a.fields), types: map[string]int{}}
	}
	if seen[path] == nil {
		seen[path] = map[string]bool{}
	}
	seen[path][mongoTypeName(value.Type)] = true
	if depth >= mongoAnalyzeMaxDepth {
		return
	}
	switch value.Type {
	case bson.TypeEmbeddedDocument:
		a.walk(value.Document(), path, depth+1, seen)
	case bson.TypeArray:
		// Like Compass, fields of subdocuments in an array share the
		// array's path: tags.name rather than tags.0.name.
		values, err := value.Array().Values()
		if err != nil {
			return
		}
		for _, item := range values {
			if item.Type == bson.TypeEmbeddedDocument {
				a.walk(item.Document(), path, depth+1, seen)
			}
		}
	}
}

func (a *mongoAnalyzer) result() MongoSchemaAnalysis {
	fields := make([]MongoFieldSummary, 0, len(a.fields))
	order := map[string]int{}
	for path, stats := range a.fields {
		types := make([]MongoTypeCount, 0, len(stats.types))
		for name, count := range stats.types {
			types = append(types, MongoTypeCount{Type: name, Count: count})
		}
		sort.Slice(types, func(i, j int) bool {
			if types[i].Count != types[j].Count {
				return types[i].Count > types[j].Count
			}
			return types[i].Type < types[j].Type
		})
		fields = append(fields, MongoFieldSummary{Path: path, Count: stats.count, Types: types})
		order[path] = stats.order
	}
	// First-seen order keeps _id first and nested fields after their parent.
	sort.Slice(fields, func(i, j int) bool { return order[fields[i].Path] < order[fields[j].Path] })
	return MongoSchemaAnalysis{Sampled: a.sampled, Fields: fields, Truncated: a.truncated}
}

// mongoTypeName uses the type names Compass and mongosh show.
func mongoTypeName(t bson.Type) string {
	switch t {
	case bson.TypeDouble:
		return "Double"
	case bson.TypeString:
		return "String"
	case bson.TypeEmbeddedDocument:
		return "Document"
	case bson.TypeArray:
		return "Array"
	case bson.TypeBinary:
		return "Binary"
	case bson.TypeUndefined:
		return "Undefined"
	case bson.TypeObjectID:
		return "ObjectId"
	case bson.TypeBoolean:
		return "Boolean"
	case bson.TypeDateTime:
		return "Date"
	case bson.TypeNull:
		return "Null"
	case bson.TypeRegex:
		return "RegExp"
	case bson.TypeDBPointer:
		return "DBPointer"
	case bson.TypeJavaScript, bson.TypeCodeWithScope:
		return "Code"
	case bson.TypeSymbol:
		return "Symbol"
	case bson.TypeInt32:
		return "Int32"
	case bson.TypeTimestamp:
		return "Timestamp"
	case bson.TypeInt64:
		return "Int64"
	case bson.TypeDecimal128:
		return "Decimal128"
	case bson.TypeMinKey:
		return "MinKey"
	case bson.TypeMaxKey:
		return "MaxKey"
	}
	return "Unknown"
}
