package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// MongoCollectionDDLInput is what Compass's index and collection buttons
// do: createIndex, dropIndex, createCollection and drop.
type MongoCollectionDDLInput struct {
	Database   string `json:"database"`
	Collection string `json:"collection"`
	Operation  string `json:"operation"`
	// Keys is the index specification, {"email": 1, "createdAt": -1}, in
	// Extended JSON; order matters, so it is decoded as an ordered document.
	Keys    json.RawMessage `json:"keys,omitempty"`
	Options json.RawMessage `json:"options,omitempty"`
	// Name is the index dropIndex drops.
	Name string `json:"name,omitempty"`
}

// MongoDDLIsDrop reports whether an operation removes something: it is
// gated like a DROP.
func MongoDDLIsDrop(operation string) bool {
	return operation == "dropIndex" || operation == "drop"
}

// ValidateMongoCollectionDDL checks the input before any policy decision, so
// a malformed request is a 400 rather than an audited attempt.
func ValidateMongoCollectionDDL(input MongoCollectionDDLInput) error {
	if strings.TrimSpace(input.Collection) == "" || strings.ContainsAny(input.Collection, "\x00$") {
		return errors.New("name the collection")
	}
	switch input.Operation {
	case "createIndex":
		if _, err := mongoIndexKeys(input.Keys); err != nil {
			return err
		}
		_, err := mongoIndexOptions(input.Options)
		return err
	case "dropIndex":
		switch strings.TrimSpace(input.Name) {
		case "":
			return errors.New("dropIndex takes the index name, as getIndexes lists it")
		case "_id_":
			return errors.New("the _id index cannot be dropped")
		case "*":
			return errors.New("drop indexes one at a time, by name")
		}
	case "createCollection", "drop":
	default:
		return fmt.Errorf("operation must be createIndex, dropIndex, createCollection or drop, not %q", input.Operation)
	}
	return nil
}

func mongoIndexKeys(raw json.RawMessage) (bson.D, error) {
	var keys bson.D
	if len(raw) == 0 || bson.UnmarshalExtJSON(raw, false, &keys) != nil || len(keys) == 0 {
		return nil, errors.New(`createIndex takes the index keys, such as {"email": 1}`)
	}
	for _, key := range keys {
		switch value := key.Value.(type) {
		case int32, int64, float64:
			if fmt.Sprint(value) != "1" && fmt.Sprint(value) != "-1" {
				return nil, fmt.Errorf("index key %s must be 1, -1 or an index type such as \"text\"", key.Key)
			}
		case string:
			switch value {
			case "text", "2dsphere", "2d", "hashed":
			default:
				return nil, fmt.Errorf("index key %s: unknown index type %q", key.Key, value)
			}
		default:
			return nil, fmt.Errorf("index key %s must be 1, -1 or an index type such as \"text\"", key.Key)
		}
	}
	return keys, nil
}

// mongoIndexOptions reads the createIndex options Compass offers; any other
// option is refused rather than silently dropped.
func mongoIndexOptions(raw json.RawMessage) (*options.IndexOptionsBuilder, error) {
	builder := options.Index()
	if len(raw) == 0 || string(raw) == "null" {
		return builder, nil
	}
	var fields bson.D
	if err := bson.UnmarshalExtJSON(raw, false, &fields); err != nil {
		return nil, fmt.Errorf("index options: %w", err)
	}
	for _, field := range fields {
		switch field.Key {
		case "name":
			name, ok := field.Value.(string)
			if !ok || name == "" {
				return nil, errors.New("index option name must be text")
			}
			builder.SetName(name)
		case "unique", "sparse", "hidden":
			flag, ok := field.Value.(bool)
			if !ok {
				return nil, fmt.Errorf("index option %s must be true or false", field.Key)
			}
			switch field.Key {
			case "unique":
				builder.SetUnique(flag)
			case "sparse":
				builder.SetSparse(flag)
			default:
				builder.SetHidden(flag)
			}
		case "expireAfterSeconds":
			var seconds int32
			switch value := field.Value.(type) {
			case int32:
				seconds = value
			case int64:
				seconds = int32(value)
			case float64:
				seconds = int32(value)
			default:
				return nil, errors.New("index option expireAfterSeconds must be a number")
			}
			builder.SetExpireAfterSeconds(seconds)
		case "partialFilterExpression":
			filter, ok := field.Value.(bson.D)
			if !ok {
				return nil, errors.New("index option partialFilterExpression must be a document")
			}
			builder.SetPartialFilterExpression(filter)
		default:
			return nil, fmt.Errorf("index option %s is not supported; use name, unique, sparse, hidden, expireAfterSeconds or partialFilterExpression", field.Key)
		}
	}
	return builder, nil
}

// MongoCollectionDDL runs a validated operation and returns what the shell
// prints: the index name for createIndex, {"ok": 1} otherwise.
func (m *Manager) MongoCollectionDDL(ctx context.Context, connection Connection, input MongoCollectionDDLInput) (any, error) {
	if err := ValidateMongoCollectionDDL(input); err != nil {
		return nil, err
	}
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	database := input.Database
	if database == "" {
		database = connection.Database
	}
	db := client.Database(database)
	collection := db.Collection(input.Collection)
	switch input.Operation {
	case "createIndex":
		keys, _ := mongoIndexKeys(input.Keys)
		builder, _ := mongoIndexOptions(input.Options)
		return collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: builder})
	case "dropIndex":
		return map[string]int{"ok": 1}, collection.Indexes().DropOne(ctx, input.Name)
	case "createCollection":
		return map[string]int{"ok": 1}, db.CreateCollection(ctx, input.Collection)
	default: // drop
		return map[string]int{"ok": 1}, collection.Drop(ctx)
	}
}
