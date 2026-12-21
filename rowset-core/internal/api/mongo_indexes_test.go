package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestMongoIndexesValidateBeforeOpeningDatabase(t *testing.T) {
	s, identity := personalServer(t)
	for _, engine := range []string{"postgres", "mongodb"} {
		body, _ := json.Marshal(map[string]any{"name": engine, "engine": engine, "host": "127.0.0.1", "port": 1, "database": "test", "tlsMode": "disable"})
		created := httptest.NewRecorder()
		s.createConnection(created, personalRequest(identity, string(body)))
		var connection struct{ ID string }
		if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &connection) != nil {
			t.Fatal(created.Body.String())
		}
		r := personalRequest(identity, "")
		r.SetPathValue("id", connection.ID)
		w := httptest.NewRecorder()
		s.mongoIndexes(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", engine, w.Code, w.Body.String())
		}
	}
	r := personalRequest(identity, "")
	r.SetPathValue("id", "missing")
	w := httptest.NewRecorder()
	s.mongoIndexes(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown connection: %d", w.Code)
	}
}

func TestLiveMongoIndexesIncludeOptionsOnReadOnlyConnection(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_MONGODB_HOST")
	if host == "" {
		t.Skip("MongoDB test server not configured")
	}
	port := 57017
	if value := os.Getenv("ROWSET_MATRIX_MONGODB_PORT"); value != "" {
		var err error
		port, err = strconv.Atoi(value)
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().SetHosts([]string{fmt.Sprintf("%s:%d", host, port)}))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	collectionName := fmt.Sprintf("rowset_index_options_%d", time.Now().UnixNano())
	collection := client.Database("rowset_test").Collection(collectionName)
	defer collection.Drop(context.Background())
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "status", Value: 1}, {Key: "total", Value: -1}}, Options: options.Index().SetName("status_total_partial").SetUnique(true).SetPartialFilterExpression(bson.D{{Key: "status", Value: "paid"}, {Key: "total", Value: bson.D{{Key: "$gt", Value: int64(9007199254740993)}}}})})
	if err != nil {
		t.Fatal(err)
	}
	s, identity := personalServer(t)
	body, _ := json.Marshal(map[string]any{"name": "mongo-indexes", "engine": "mongodb", "host": host, "port": port, "database": "rowset_test", "tlsMode": "disable", "readOnly": true})
	created := httptest.NewRecorder()
	s.createConnection(created, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &connection) != nil {
		t.Fatal(created.Body.String())
	}
	r := personalRequest(identity, "")
	r.SetPathValue("id", connection.ID)
	r.URL.RawQuery = url.Values{"collection": {collectionName}, "database": {"rowset_test"}}.Encode()
	w := httptest.NewRecorder()
	s.mongoIndexes(w, r)
	var result struct {
		Indexes []struct {
			Name                    string
			Key                     map[string]map[string]string
			Unique                  bool
			PartialFilterExpression map[string]json.RawMessage
		}
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	for _, index := range result.Indexes {
		if index.Name == "status_total_partial" {
			if index.Key["status"]["$numberInt"] != "1" || index.Key["total"]["$numberInt"] != "-1" || !index.Unique || string(index.PartialFilterExpression["status"]) != `"paid"` || !strings.Contains(string(index.PartialFilterExpression["total"]), "$numberLong") || !strings.Contains(string(index.PartialFilterExpression["total"]), "9007199254740993") {
				t.Fatalf("options lost: %+v", index)
			}
			return
		}
	}
	t.Fatal("created index was not listed", w.Body.String())
}
