package engine

import (
	"context"
	"encoding/json"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// MongoExplainInput is a find (filter, projection, sort, skip, limit) or,
// with Pipeline set, an aggregation to explain. Analyze runs it to report
// executionStats (documents and keys examined, time); without it only the
// planner's choice is returned, as Compass's Explain Plan shows them.
type MongoExplainInput struct {
	MongoFindInput
	Pipeline json.RawMessage `json:"pipeline"`
	Analyze  bool            `json:"analyze"`
}

// MongoExplain runs the explain command and returns its reply as relaxed
// Extended JSON. The filter, projection and pipeline pass the same checks
// as a find or aggregate, since executionStats runs the query.
func (m *Manager) MongoExplain(ctx context.Context, connection Connection, input MongoExplainInput) (json.RawMessage, error) {
	inner, err := mongoExplainTarget(input)
	if err != nil {
		return nil, err
	}
	verbosity := "queryPlanner"
	if input.Analyze {
		verbosity = "executionStats"
	}
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	reply, err := client.Database(connection.Database).RunCommand(ctx, bson.D{{Key: "explain", Value: inner}, {Key: "verbosity", Value: verbosity}}).Raw()
	if err != nil {
		return nil, err
	}
	data, err := bson.MarshalExtJSON(reply, false, false)
	return json.RawMessage(data), err
}

// mongoExplainTarget builds the find or aggregate command being explained.
func mongoExplainTarget(input MongoExplainInput) (bson.D, error) {
	if len(input.Pipeline) > 0 {
		if input.Collection == "" {
			return nil, errors.New("collection is required")
		}
		pipeline, err := ValidateMongoPipeline(input.Pipeline)
		if err != nil {
			return nil, err
		}
		return bson.D{{Key: "aggregate", Value: input.Collection}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}, nil
	}
	spec, err := parseMongoFind(input.MongoFindInput)
	if err != nil {
		return nil, err
	}
	find := bson.D{{Key: "find", Value: input.Collection}, {Key: "filter", Value: spec.filter}}
	if len(spec.project) > 0 {
		find = append(find, bson.E{Key: "projection", Value: spec.project})
	}
	if len(spec.sort) > 0 {
		find = append(find, bson.E{Key: "sort", Value: spec.sort})
	}
	if input.Skip > 0 {
		find = append(find, bson.E{Key: "skip", Value: int64(input.Skip)})
	}
	return append(find, bson.E{Key: "limit", Value: int64(input.Limit)}), nil
}
