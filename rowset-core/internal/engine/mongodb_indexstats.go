package engine

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// MongoIndexStat is what Compass's Indexes tab shows next to a definition:
// how often the index was used since the server (or the index) started,
// and its size on disk. Size is nil when the server did not report it.
type MongoIndexStat struct {
	Ops   int64  `json:"ops"`
	Since string `json:"since,omitempty"`
	Size  *int64 `json:"size,omitempty"`
}

// MongoIndexStats reads $indexStats and $collStats storage sizes. On a
// sharded cluster each shard reports its own numbers; they are added up and
// the earliest since is kept. Both stages need privileges a read-only user
// may lack, so callers treat an error as "no usage numbers", not a failure.
func (m *Manager) MongoIndexStats(ctx context.Context, connection Connection, collection string) (map[string]MongoIndexStat, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	target := client.Database(connection.Database).Collection(collection)
	stats := map[string]MongoIndexStat{}
	var usage []struct {
		Name     string `bson:"name"`
		Accesses struct {
			Ops   bson.RawValue `bson:"ops"`
			Since time.Time     `bson:"since"`
		} `bson:"accesses"`
	}
	if err := mongoAggregateAll(ctx, target, bson.A{bson.D{{Key: "$indexStats", Value: bson.D{}}}}, &usage); err != nil {
		return nil, err
	}
	for _, index := range usage {
		stat := stats[index.Name]
		stat.Ops += mongoInt64(index.Accesses.Ops)
		if since := index.Accesses.Since.UTC().Format(time.RFC3339); !index.Accesses.Since.IsZero() && (stat.Since == "" || since < stat.Since) {
			stat.Since = since
		}
		stats[index.Name] = stat
	}
	var storage []struct {
		StorageStats struct {
			IndexSizes map[string]bson.RawValue `bson:"indexSizes"`
		} `bson:"storageStats"`
	}
	if err := mongoAggregateAll(ctx, target, bson.A{bson.D{{Key: "$collStats", Value: bson.D{{Key: "storageStats", Value: bson.D{}}}}}}, &storage); err != nil {
		return stats, nil // usage without sizes is still worth showing
	}
	for _, shard := range storage {
		for name, value := range shard.StorageStats.IndexSizes {
			stat := stats[name]
			size := mongoInt64(value)
			if stat.Size != nil {
				size += *stat.Size
			}
			stat.Size = &size
			stats[name] = stat
		}
	}
	return stats, nil
}

func mongoAggregateAll(ctx context.Context, collection *mongo.Collection, pipeline bson.A, into any) error {
	cursor, err := collection.Aggregate(ctx, pipeline)
	if err != nil {
		return err
	}
	return cursor.All(ctx, into)
}

// mongoInt64 reads a count the server may send as int32, int64 or double.
func mongoInt64(value bson.RawValue) int64 {
	if number, ok := value.AsInt64OK(); ok {
		return number
	}
	if number, ok := value.DoubleOK(); ok {
		return int64(number)
	}
	return 0
}
