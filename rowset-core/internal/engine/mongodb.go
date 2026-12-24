package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"
	"golang.org/x/crypto/ssh"
)

// mongoSSHDialer forwards every address the driver dials (the seed host and
// any replica set member discovered afterward) through one SSH tunnel.
type mongoSSHDialer struct{ client *ssh.Client }

func (d mongoSSHDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return tunnelDial(ctx, d.client, network, addr)
}

// mongoClient returns the connection's shared client (see mongoClients)
// and the release every caller must defer.
func mongoClient(ctx context.Context, connection Connection) (*mongo.Client, func(), error) {
	return mongoClients.checkout(poolKey(connection), func() (*mongo.Client, *ssh.Client, error) {
		return openMongoClient(ctx, connection)
	})
}

// MongoSRVScheme in front of a MongoDB host makes it a DNS seed list, the
// address MongoDB Atlas hands out: the name's SRV records list the servers.
const MongoSRVScheme = "mongodb+srv://"

// MongoSRVHost returns the name behind mongodb+srv:// and whether host is
// such an address.
func MongoSRVHost(host string) (string, bool) {
	host = strings.TrimSpace(host)
	if len(host) < len(MongoSRVScheme) || !strings.EqualFold(host[:len(MongoSRVScheme)], MongoSRVScheme) {
		return host, false
	}
	return strings.TrimSuffix(host[len(MongoSRVScheme):], "/"), true
}

// ValidateMongoSRVHost accepts only a DNS name, so nothing else of a pasted
// URL (credentials, options) is stored as the host.
func ValidateMongoSRVHost(name string) error {
	for _, ch := range name {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return errors.New("a mongodb+srv:// host is only the cluster's name, without credentials, port or options")
		}
	}
	if !strings.Contains(strings.Trim(name, "."), ".") {
		return errors.New("a mongodb+srv:// host needs the cluster's full name, like cluster0.abcde.mongodb.net")
	}
	return nil
}

// mongoOptions turns a connection into driver options. For a mongodb+srv
// address it looks the servers up in DNS; the names it finds, not the
// address itself, are what their certificates are checked against.
func mongoOptions(connection Connection) (*options.ClientOptions, error) {
	name, srv := MongoSRVHost(connection.Host)
	opts, certificateHost := options.Client(), connection.Host
	if srv {
		if err := ValidateMongoSRVHost(name); err != nil {
			return nil, err
		}
		certificateHost = ""
	}
	tls, err := tlsConfig(connection.TLS, certificateHost)
	if err != nil {
		return nil, err
	}
	if srv {
		// The driver turns TLS on for these addresses unless told otherwise.
		opts.ApplyURI(fmt.Sprintf("%s%s/?tls=%t", MongoSRVScheme, name, tls != nil))
		if err := opts.Validate(); err != nil {
			return nil, fmt.Errorf("could not look up %s%s: %w", MongoSRVScheme, name, err)
		}
	} else {
		opts.SetHosts([]string{net.JoinHostPort(connection.Host, fmt.Sprint(connection.Port))})
	}
	opts.SetConnectTimeout(10 * time.Second).SetServerSelectionTimeout(10 * time.Second)
	if tls != nil {
		opts.SetTLSConfig(tls)
	}
	if connection.Username != "" {
		opts.SetAuth(options.Credential{AuthSource: "admin", Username: connection.Username, Password: connection.Password})
	}
	return opts, nil
}

// openMongoClient builds a driver client and, when configured, the SSH
// tunnel it dials through.
func openMongoClient(ctx context.Context, connection Connection) (*mongo.Client, *ssh.Client, error) {
	opts, err := mongoOptions(connection)
	if err != nil {
		return nil, nil, err
	}
	var tunnel *ssh.Client
	if connection.SSH.enabled() {
		tunnel, err = dialSSH(ctx, connection.SSH, nil)
		if err != nil {
			return nil, nil, err
		}
		opts.SetDialer(mongoSSHDialer{client: tunnel})
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		if tunnel != nil {
			_ = tunnel.Close()
		}
		return nil, nil, err
	}
	return client, tunnel, nil
}
func closeMongo(client *mongo.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = client.Disconnect(ctx)
}
func mongoTest(ctx context.Context, connection Connection) error {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	return plainServerHint(connection, client.Ping(ctx, readpref.Primary()))
}
func mongoDatabases(ctx context.Context, connection Connection) ([]string, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	names, err := client.ListDatabaseNames(ctx, bson.D{})
	return names, plainServerHint(connection, err)
}

func mongoSchema(ctx context.Context, connection Connection) (Schema, error) {
	result := Schema{Tables: map[string][]Column{}, Indexes: map[string][]Index{}, Views: map[string]bool{}}
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return result, err
	}
	defer cleanup()
	names, err := client.Database(connection.Database).ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return result, err
	}
	for _, name := range names {
		result.Tables[tableKey(connection.Database, name)] = []Column{{Schema: connection.Database, Table: name, Name: "document", DataType: "BSON", Nullable: false}}
	}
	return result, nil
}

// Fetch indexes only for the opened collection; schema discovery must not
// issue a listIndexes request for every collection in a large database.
func (m *Manager) MongoIndexes(ctx context.Context, connection Connection, collection string) ([]json.RawMessage, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	cursor, err := client.Database(connection.Database).Collection(collection).Indexes().List(ctx)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	indexes := make([]json.RawMessage, 0)
	for cursor.Next(ctx) {
		// Keep BSON numbers exact, just like document queries. Partial filters
		// can contain int64 values that browser JSON numbers cannot represent.
		data, err := bson.MarshalExtJSON(cursor.Current, true, false)
		if err != nil {
			return nil, err
		}
		indexes = append(indexes, json.RawMessage(data))
	}
	return indexes, cursor.Err()
}

type MongoFindInput struct {
	Database   string          `json:"database"`
	Collection string          `json:"collection"`
	Filter     json.RawMessage `json:"filter"`
	Project    json.RawMessage `json:"project"`
	Sort       json.RawMessage `json:"sort"`
	Skip       int             `json:"skip"`
	Limit      int             `json:"limit"`
	MaxTimeMs  int64           `json:"maxTimeMs"`
}

func ParseMongoFilter(raw json.RawMessage) (bson.D, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var filter bson.D
	if err := bson.UnmarshalExtJSON(raw, false, &filter); err != nil {
		return nil, fmt.Errorf("filter must be an Extended JSON object: %w", err)
	}
	// This explorer only finds documents; server-side JavaScript is not needed.
	if mongoOperatorIn(filter, mongoJavaScriptOperators) != "" {
		return nil, errors.New("server-side JavaScript is not supported in document filters")
	}
	return filter, nil
}

// ParseMongoProjection reads a find projection. Projections take
// aggregation expressions, so $function would run JavaScript like a filter.
func ParseMongoProjection(raw json.RawMessage) (bson.D, error) {
	var project bson.D
	if len(raw) == 0 {
		return project, nil
	}
	if err := bson.UnmarshalExtJSON(raw, false, &project); err != nil {
		return nil, errors.New("project must be an object of field names and 0 or 1")
	}
	if mongoOperatorIn(project, mongoJavaScriptOperators) != "" {
		return nil, errors.New("server-side JavaScript is not supported in projections")
	}
	return project, nil
}

// mongoJavaScriptOperators run server-side JavaScript.
var mongoJavaScriptOperators = map[string]bool{"$where": true, "$function": true, "$accumulator": true}

// mongoOperatorIn returns the first key of operators found anywhere in v,
// at any depth, or "".
func mongoOperatorIn(v any, operators map[string]bool) string {
	switch x := v.(type) {
	case bson.D:
		for _, e := range x {
			if operators[e.Key] {
				return e.Key
			}
			if found := mongoOperatorIn(e.Value, operators); found != "" {
				return found
			}
		}
	case bson.A:
		for _, e := range x {
			if found := mongoOperatorIn(e, operators); found != "" {
				return found
			}
		}
	}
	return ""
}

type MongoInsertInput struct {
	Database   string          `json:"database"`
	Collection string          `json:"collection"`
	Document   json.RawMessage `json:"document"`
}

// MongoInsertOne inserts one document, returning its _id as Extended JSON.
func (m *Manager) MongoInsertOne(ctx context.Context, connection Connection, input MongoInsertInput) (string, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return "", err
	}
	defer cleanup()
	return mongoInsertOneWith(ctx, client, connection.Database, input)
}

func mongoInsertOneWith(ctx context.Context, client *mongo.Client, database string, input MongoInsertInput) (string, error) {
	if strings.TrimSpace(input.Collection) == "" {
		return "", errors.New("collection is required")
	}
	var document bson.D
	if err := bson.UnmarshalExtJSON(input.Document, false, &document); err != nil {
		return "", fmt.Errorf("document must be an Extended JSON object: %w", err)
	}
	result, err := client.Database(database).Collection(input.Collection).InsertOne(ctx, document)
	if err != nil {
		return "", err
	}
	return marshalExtJSONValue(result.InsertedID)
}

type MongoInsertManyInput struct {
	Database   string            `json:"database"`
	Collection string            `json:"collection"`
	Documents  []json.RawMessage `json:"documents"`
}

// MongoInsertMany inserts several documents in one write, returning each
// inserted _id as Extended JSON, in the same order as Documents.
func (m *Manager) MongoInsertMany(ctx context.Context, connection Connection, input MongoInsertManyInput) ([]string, error) {
	if strings.TrimSpace(input.Collection) == "" {
		return nil, errors.New("collection is required")
	}
	if len(input.Documents) == 0 {
		return nil, errors.New("at least one document is required")
	}
	if len(input.Documents) > 10000 {
		return nil, errors.New("at most 10000 documents can be inserted at once")
	}
	docs := make([]any, len(input.Documents))
	for i, raw := range input.Documents {
		var document bson.D
		if err := bson.UnmarshalExtJSON(raw, false, &document); err != nil {
			return nil, fmt.Errorf("document %d must be an Extended JSON object: %w", i+1, err)
		}
		docs[i] = document
	}
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	result, err := client.Database(connection.Database).Collection(input.Collection).InsertMany(ctx, docs)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(result.InsertedIDs))
	for i, id := range result.InsertedIDs {
		encoded, err := marshalExtJSONValue(id)
		if err != nil {
			return nil, err
		}
		ids[i] = encoded
	}
	return ids, nil
}

// marshalExtJSONValue Extended-JSON-encodes a single BSON value (as opposed
// to a whole document). bson.MarshalExtJSON only writes documents; asked to
// write a bare scalar like an ObjectID at the top level, the value writer
// errors ("... positioned on a TopLevel") instead of producing JSON, so the
// value is wrapped in a one-field document and unwrapped again here.
func marshalExtJSONValue(value any) (string, error) {
	wrapped, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: value}}, true, false)
	if err != nil {
		return "", err
	}
	var parsed struct {
		V json.RawMessage `json:"v"`
	}
	if err := json.Unmarshal(wrapped, &parsed); err != nil {
		return "", err
	}
	return string(parsed.V), nil
}

type MongoUpdateInput struct {
	Database   string          `json:"database"`
	Collection string          `json:"collection"`
	Filter     json.RawMessage `json:"filter"`
	Update     json.RawMessage `json:"update"`
	// Many updates every matching document (updateMany) instead of the
	// first. The filter must still restrict something.
	Many bool `json:"many,omitempty"`
}

// MongoUpdateOne applies an update-operator document ($set, $unset, ...) to
// the first document matching filter. A full-document replacement is
// rejected: every operator update stays reviewable field by field.
func (m *Manager) MongoUpdateOne(ctx context.Context, connection Connection, input MongoUpdateInput) (int64, int64, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return 0, 0, err
	}
	defer cleanup()
	return mongoUpdateOneWith(ctx, client, connection.Database, input)
}

func mongoUpdateOneWith(ctx context.Context, client *mongo.Client, database string, input MongoUpdateInput) (int64, int64, error) {
	if strings.TrimSpace(input.Collection) == "" {
		return 0, 0, errors.New("collection is required")
	}
	filter, err := ParseMongoFilter(input.Filter)
	if err != nil {
		return 0, 0, err
	}
	if !mongoHasPredicate(filter) {
		return 0, 0, errors.New("update requires a non-empty filter")
	}
	var update bson.D
	if err := bson.UnmarshalExtJSON(input.Update, false, &update); err != nil {
		return 0, 0, fmt.Errorf("update must be an Extended JSON object: %w", err)
	}
	if len(update) == 0 {
		return 0, 0, errors.New("update is required")
	}
	for _, entry := range update {
		if !strings.HasPrefix(entry.Key, "$") {
			return 0, 0, errors.New("update must use operators such as $set, $unset or $inc; a full-document replacement is not supported")
		}
	}
	collection := client.Database(database).Collection(input.Collection)
	var result *mongo.UpdateResult
	if input.Many {
		result, err = collection.UpdateMany(ctx, filter, update)
	} else {
		result, err = collection.UpdateOne(ctx, filter, update)
	}
	if err != nil {
		return 0, 0, err
	}
	return result.MatchedCount, result.ModifiedCount, nil
}

// MongoReplaceInput is used only for row-backup restore: putting a document
// back exactly as it was captured, not for general use, which is why it
// skips MongoUpdateOne's "operators only" rule that protects hand-typed
// writes from an accidental full-document replacement.
type MongoReplaceInput struct {
	Database   string          `json:"database"`
	Collection string          `json:"collection"`
	Filter     json.RawMessage `json:"filter"`
	Document   json.RawMessage `json:"document"`
}

func (m *Manager) MongoReplaceOne(ctx context.Context, connection Connection, input MongoReplaceInput) error {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	return mongoReplaceOneWith(ctx, client, connection.Database, input)
}

func mongoReplaceOneWith(ctx context.Context, client *mongo.Client, database string, input MongoReplaceInput) error {
	if strings.TrimSpace(input.Collection) == "" {
		return errors.New("collection is required")
	}
	filter, err := ParseMongoFilter(input.Filter)
	if err != nil {
		return err
	}
	if !mongoHasPredicate(filter) {
		return errors.New("replace requires a non-empty filter")
	}
	var document bson.D
	if err := bson.UnmarshalExtJSON(input.Document, false, &document); err != nil {
		return fmt.Errorf("document must be an Extended JSON object: %w", err)
	}
	_, err = client.Database(database).Collection(input.Collection).ReplaceOne(ctx, filter, document, options.Replace().SetUpsert(true))
	return err
}

type MongoDeleteInput struct {
	Database   string          `json:"database"`
	Collection string          `json:"collection"`
	Filter     json.RawMessage `json:"filter"`
	// Many deletes every matching document (deleteMany) instead of the
	// first. The filter must still restrict something.
	Many bool `json:"many,omitempty"`
}

// MongoDeleteOne removes the first document matching filter, or every one
// with Many.
func (m *Manager) MongoDeleteOne(ctx context.Context, connection Connection, input MongoDeleteInput) (int64, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	return mongoDeleteOneWith(ctx, client, connection.Database, input)
}

func mongoDeleteOneWith(ctx context.Context, client *mongo.Client, database string, input MongoDeleteInput) (int64, error) {
	if strings.TrimSpace(input.Collection) == "" {
		return 0, errors.New("collection is required")
	}
	filter, err := ParseMongoFilter(input.Filter)
	if err != nil {
		return 0, err
	}
	if !mongoHasPredicate(filter) {
		return 0, errors.New("delete requires a non-empty filter")
	}
	collection := client.Database(database).Collection(input.Collection)
	var result *mongo.DeleteResult
	if input.Many {
		result, err = collection.DeleteMany(ctx, filter)
	} else {
		result, err = collection.DeleteOne(ctx, filter)
	}
	if err != nil {
		return 0, err
	}
	return result.DeletedCount, nil
}

// mongoHasPredicate reports whether filter restricts anything, the same
// conservative rule the API guardrail statement uses for reads.
func mongoHasPredicate(filter bson.D) bool {
	for _, entry := range filter {
		if !strings.HasPrefix(entry.Key, "$") {
			return true
		}
		if clauses, ok := entry.Value.(bson.A); ok && len(clauses) > 0 {
			return true
		}
	}
	return false
}

// MongoTransaction pins one client and session across several document
// writes. MongoDB only accepts a transaction number on a replica set member
// or mongos; a standalone mongod rejects the first operation inside it with
// a clear driver error ("Transaction numbers are only allowed on a replica
// set member or mongos"), which callers should surface as-is rather than
// translate, since it already explains the fix.
type MongoTransaction struct {
	client   *mongo.Client
	cleanup  func()
	session  *mongo.Session
	sessCtx  context.Context
	cancel   context.CancelFunc
	database string
	finish   sync.Once
	finished bool
}

// MongoBegin starts a session and a transaction on it.
func (m *Manager) MongoBegin(ctx context.Context, connection Connection) (*MongoTransaction, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	session, err := client.StartSession()
	if err != nil {
		cleanup()
		return nil, err
	}
	if err := session.StartTransaction(); err != nil {
		session.EndSession(context.Background())
		cleanup()
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	return &MongoTransaction{
		client:   client,
		cleanup:  cleanup,
		session:  session,
		sessCtx:  mongo.NewSessionContext(lifetime, session),
		cancel:   cancel,
		database: connection.Database,
	}, nil
}

func (t *MongoTransaction) InsertOne(input MongoInsertInput) (string, error) {
	return mongoInsertOneWith(t.sessCtx, t.client, t.database, input)
}

func (t *MongoTransaction) UpdateOne(input MongoUpdateInput) (int64, int64, error) {
	return mongoUpdateOneWith(t.sessCtx, t.client, t.database, input)
}

func (t *MongoTransaction) DeleteOne(input MongoDeleteInput) (int64, error) {
	return mongoDeleteOneWith(t.sessCtx, t.client, t.database, input)
}

// FindMany reads inside the transaction's own session, for row-backup
// capture: it must see the pre-write state consistently with the write that
// follows it in the same transaction, not a separate connection's view.
func (t *MongoTransaction) FindMany(input MongoFindInput) ([]json.RawMessage, bool, error) {
	return mongoFindWith(t.sessCtx, t.client, t.database, input)
}

func (t *MongoTransaction) close() {
	t.finish.Do(func() {
		t.finished = true
		t.session.EndSession(context.Background())
		t.cancel()
		t.cleanup()
	})
}

func (t *MongoTransaction) Commit() error {
	if t.finished {
		return errors.New("transaction already finished")
	}
	err := t.session.CommitTransaction(context.Background())
	t.close()
	return err
}

func (t *MongoTransaction) Rollback() error {
	if t.finished {
		return nil
	}
	err := t.session.AbortTransaction(context.Background())
	t.close()
	return err
}

type MongoAggregateInput struct {
	Database   string          `json:"database"`
	Collection string          `json:"collection"`
	Pipeline   json.RawMessage `json:"pipeline"`
	MaxTimeMs  int64           `json:"maxTimeMs"`
	Limit      int             `json:"limit"`
}

// forbiddenAggregationStages are refused anywhere in a pipeline, nested in
// $facet or an expression included: stages that write ($out, $merge),
// server-side JavaScript ($function, $accumulator, $where) and stages that
// read other collections or the server's sessions ($lookup, $graphLookup,
// $unionWith, $currentOp, $listSessions, $planCacheStats). Aggregation here
// is read-only and scoped to the one collection given.
var forbiddenAggregationStages = map[string]bool{
	"$out": true, "$merge": true, "$function": true, "$accumulator": true, "$where": true,
	"$lookup": true, "$graphLookup": true, "$unionWith": true,
	"$currentOp": true, "$listSessions": true, "$listLocalSessions": true, "$planCacheStats": true,
}

func ValidateMongoPipeline(raw json.RawMessage) (bson.A, error) {
	var pipeline bson.A
	if err := bson.UnmarshalExtJSON(raw, false, &pipeline); err != nil {
		return nil, fmt.Errorf("pipeline must be an Extended JSON array of stage objects: %w", err)
	}
	if len(pipeline) == 0 {
		return nil, errors.New("pipeline must have at least one stage")
	}
	for _, stage := range pipeline {
		if _, ok := stage.(bson.D); !ok {
			return nil, errors.New("each pipeline stage must be an object")
		}
	}
	if found := mongoOperatorIn(pipeline, forbiddenAggregationStages); found != "" {
		return nil, fmt.Errorf("%s is not supported; aggregation here is read-only and reads only this collection", found)
	}
	return pipeline, nil
}

// MongoAggregate runs a read-only aggregation pipeline against one
// collection. $out/$merge, server-side JavaScript and cross-collection
// stages are rejected before anything runs.
func (m *Manager) MongoAggregate(ctx context.Context, connection Connection, input MongoAggregateInput) ([]json.RawMessage, bool, error) {
	if strings.TrimSpace(input.Collection) == "" || strings.ContainsRune(input.Collection, 0) {
		return nil, false, errors.New("collection is required")
	}
	pipeline, err := ValidateMongoPipeline(input.Pipeline)
	if err != nil {
		return nil, false, err
	}
	if input.MaxTimeMs < 0 || input.MaxTimeMs > 600000 {
		return nil, false, errors.New("maxTimeMs must be between 0 and 600000")
	}
	if input.Limit < 1 || input.Limit > 10000 {
		return nil, false, errors.New("limit must be between 1 and 10000")
	}
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	opts := options.Aggregate()
	if input.MaxTimeMs > 0 {
		var timeoutCancel context.CancelFunc
		ctx, timeoutCancel = context.WithTimeout(ctx, time.Duration(input.MaxTimeMs)*time.Millisecond)
		defer timeoutCancel()
	}
	cursor, err := client.Database(connection.Database).Collection(input.Collection).Aggregate(ctx, pipeline, opts)
	if err != nil {
		return nil, false, err
	}
	defer cursor.Close(ctx)
	docs := []json.RawMessage{}
	for cursor.Next(ctx) {
		if len(docs) == input.Limit {
			return docs, true, nil
		}
		raw, err := bson.MarshalExtJSON(cursor.Current, true, false)
		if err != nil {
			return nil, false, err
		}
		docs = append(docs, json.RawMessage(raw))
	}
	return docs, false, cursor.Err()
}

func (m *Manager) MongoFind(ctx context.Context, connection Connection, input MongoFindInput) ([]json.RawMessage, bool, error) {
	client, cleanup, err := mongoClient(ctx, connection)
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	return mongoFindWith(ctx, client, connection.Database, input)
}

// mongoFindSpec is a validated find: filter, sort and projection parsed
// and checked for server-side JavaScript.
type mongoFindSpec struct {
	filter, sort, project bson.D
}

func parseMongoFind(input MongoFindInput) (mongoFindSpec, error) {
	var spec mongoFindSpec
	if strings.TrimSpace(input.Collection) == "" || strings.ContainsRune(input.Collection, 0) {
		return spec, errors.New("collection is required")
	}
	var err error
	if spec.filter, err = ParseMongoFilter(input.Filter); err != nil {
		return spec, err
	}
	if len(input.Sort) > 0 {
		if err = bson.UnmarshalExtJSON(input.Sort, false, &spec.sort); err != nil {
			return spec, errors.New("sort must be an object of field names and 1 or -1")
		}
	}
	for _, e := range spec.sort {
		if fmt.Sprint(e.Value) != "1" && fmt.Sprint(e.Value) != "-1" {
			return spec, errors.New("sort directions must be 1 or -1")
		}
	}
	if spec.project, err = ParseMongoProjection(input.Project); err != nil {
		return spec, err
	}
	if input.Skip < 0 {
		return spec, errors.New("skip must be zero or a positive integer")
	}
	if input.MaxTimeMs < 0 || input.MaxTimeMs > 600000 {
		return spec, errors.New("maxTimeMs must be between 0 and 600000")
	}
	if input.Limit < 1 || input.Limit > 10000 {
		return spec, errors.New("limit must be between 1 and 10000")
	}
	return spec, nil
}

func mongoFindWith(ctx context.Context, client *mongo.Client, database string, input MongoFindInput) ([]json.RawMessage, bool, error) {
	spec, err := parseMongoFind(input)
	if err != nil {
		return nil, false, err
	}
	sort, project := spec.sort, spec.project
	filter := spec.filter
	opts := options.Find().SetLimit(int64(input.Limit + 1))
	if len(sort) > 0 {
		opts.SetSort(sort)
	}
	if len(project) > 0 {
		opts.SetProjection(project)
	}
	if input.Skip > 0 {
		opts.SetSkip(int64(input.Skip))
	}
	if input.MaxTimeMs > 0 {
		var timeoutCancel context.CancelFunc
		ctx, timeoutCancel = context.WithTimeout(ctx, time.Duration(input.MaxTimeMs)*time.Millisecond)
		defer timeoutCancel()
	}
	cursor, err := client.Database(database).Collection(input.Collection).Find(ctx, filter, opts)
	if err != nil {
		return nil, false, err
	}
	defer cursor.Close(ctx)
	docs := []json.RawMessage{}
	for cursor.Next(ctx) {
		if len(docs) == input.Limit {
			return docs, true, nil
		}
		raw, err := bson.MarshalExtJSON(cursor.Current, true, false)
		if err != nil {
			return nil, false, err
		}
		docs = append(docs, json.RawMessage(raw))
	}
	return docs, false, cursor.Err()
}
