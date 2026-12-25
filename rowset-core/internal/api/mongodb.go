package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func (s *Server) mongoIndexes(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	collection := r.URL.Query().Get("collection")
	if strings.TrimSpace(collection) == "" || strings.ContainsAny(collection, "\x00\r\n") {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	target, err := s.metadataEngineConnection(r.Context(), connection, r.URL.Query().Get("database"))
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, 0, 30*time.Second)
	defer cancel()
	indexes, err := s.engines.MongoIndexes(ctx, target, collection)
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	reply := map[string]any{"indexes": indexes}
	// Usage and sizes need the indexStats/collStats privileges; without
	// them the definitions are still listed, with the reason.
	if stats, err := s.engines.MongoIndexStats(ctx, target, collection); err != nil {
		reply["statsError"] = err.Error()
	} else {
		reply["stats"] = stats
	}
	writeJSON(w, http.StatusOK, reply)
}

// mongoAnalyzeSchema samples a collection and reports its fields, types and
// how often each appears (Compass's Schema tab). It reads documents, so it
// passes the same read policies as a find without a filter.
func (s *Server) mongoAnalyzeSchema(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	query := r.URL.Query()
	collection := strings.TrimSpace(query.Get("collection"))
	if collection == "" || strings.ContainsAny(collection, "\x00\r\n") {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	sample := 1000
	if raw := query.Get("sample"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 10000 {
			writeError(w, 400, "BAD_REQUEST", "sample must be between 1 and 10000")
			return
		}
		sample = value
	}
	database := query.Get("database")
	if database == "" {
		database = connection.Database
	}
	info := nosqlStatement(sqlguard.Select, database, collection, false)
	statement := fmt.Sprintf(`{"analyzeSchema":%q,"sample":%d}`, collection, sample)
	target, ctx, cancel, run := s.nosqlRead(w, r, connection, database, info, statement, &sample, 2*time.Minute)
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	analysis, err := s.engines.MongoAnalyzeSchema(ctx, target, collection, sample)
	if _, ok := s.recordOutcome(w, r, connection, statement, started, int64(analysis.Sampled), err); !ok {
		return
	}
	writeJSON(w, 200, analysis)
}

func (s *Server) mongoFind(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	var input engine.MongoFindInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	if input.Collection == "" || strings.ContainsAny(input.Collection, "\x00\r\n") {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	if input.Limit == 0 {
		input.Limit = 100
	}
	if input.Limit < 1 || input.Limit > 10000 {
		writeError(w, 400, "BAD_REQUEST", "limit must be between 1 and 10000")
		return
	}
	filter, err := engine.ParseMongoFilter(input.Filter)
	if err != nil {
		writeError(w, 400, "BAD_REQUEST", err.Error())
		return
	}
	database := cmp.Or(input.Database, connection.Database)
	// Represents the read for existing table/schema and SELECT policies; it
	// is never turned into SQL text or sent to a database.
	info := nosqlStatement(sqlguard.Select, database, input.Collection, mongoFilterHasPredicate(filter))
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlRead(w, r, connection, database, info, string(raw), &input.Limit, 10*time.Minute)
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	docs, truncated, err := s.engines.MongoFind(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, int64(len(docs)), err)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"documents": docs, "truncated": truncated, "durationMs": duration, "limit": input.Limit})
}

func (s *Server) mongoAggregate(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	var input engine.MongoAggregateInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	if input.Collection == "" || strings.ContainsAny(input.Collection, "\x00\r\n") {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	if input.Limit == 0 {
		input.Limit = 100
	}
	if input.Limit < 1 || input.Limit > 10000 {
		writeError(w, 400, "BAD_REQUEST", "limit must be between 1 and 10000")
		return
	}
	if _, err := engine.ValidateMongoPipeline(input.Pipeline); err != nil {
		writeError(w, 400, "BAD_REQUEST", err.Error())
		return
	}
	database := cmp.Or(input.Database, connection.Database)
	// A pipeline is always treated as scoped (HasWhere: true): its stages
	// are already explicit about what they operate on, unlike a bare find({}).
	info := nosqlStatement(sqlguard.Select, database, input.Collection, true)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlRead(w, r, connection, database, info, string(raw), &input.Limit, 10*time.Minute)
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	docs, truncated, err := s.engines.MongoAggregate(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, int64(len(docs)), err)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"documents": docs, "truncated": truncated, "durationMs": duration, "limit": input.Limit})
}

func (s *Server) mongoInsert(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	var input engine.MongoInsertInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	if input.Collection == "" {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	database := cmp.Or(input.Database, connection.Database)
	info := nosqlStatement(sqlguard.Insert, database, input.Collection, false)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	id, err := s.engines.MongoInsertOne(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, 1, err)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"id": json.RawMessage(id), "durationMs": duration})
}

// mongoInsertMany is mongoInsert for several documents in one write (up to
// 10,000), the same "no bulk APIs" limit row backups and CSV import use.
func (s *Server) mongoInsertMany(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	var input engine.MongoInsertManyInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	if input.Collection == "" {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	if len(input.Documents) == 0 {
		writeError(w, 400, "BAD_REQUEST", "at least one document is required")
		return
	}
	if len(input.Documents) > 10000 {
		writeError(w, 400, "BAD_REQUEST", "at most 10000 documents can be inserted at once")
		return
	}
	database := cmp.Or(input.Database, connection.Database)
	info := nosqlStatement(sqlguard.Insert, database, input.Collection, false)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	ids, err := s.engines.MongoInsertMany(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, int64(len(ids)), err)
	if !ok {
		return
	}
	rawIDs := make([]json.RawMessage, len(ids))
	for i, id := range ids {
		rawIDs[i] = json.RawMessage(id)
	}
	writeJSON(w, 200, map[string]any{"ids": rawIDs, "durationMs": duration})
}

func (s *Server) mongoUpdate(w http.ResponseWriter, r *http.Request) {
	if connection, ok := s.familyConnection(w, r, mongoEngines); ok {
		s.mongoUpdateOn(w, r, connection, nil)
	}
}

func (s *Server) mongoDelete(w http.ResponseWriter, r *http.Request) {
	if connection, ok := s.familyConnection(w, r, mongoEngines); ok {
		s.mongoDeleteOn(w, r, connection, nil)
	}
}

// mongoUpdateOn updates on its own, or inside transaction when it is set.
func (s *Server) mongoUpdateOn(w http.ResponseWriter, r *http.Request, connection domain.Connection, transaction *mongoTxnEntry) {
	var input struct {
		engine.MongoUpdateInput
		Backup bool `json:"backup"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	raw, _ := json.Marshal(input)
	change := mongoChange{kind: sqlguard.Update, database: input.Database, collection: input.Collection, filter: input.Filter, many: input.Many, backup: input.Backup, statement: string(raw)}
	s.runMongoChange(w, r, connection, transaction, change, func(ctx context.Context, target engine.Connection) (int64, map[string]any, error) {
		var matched, modified int64
		var err error
		if transaction != nil {
			matched, modified, err = transaction.transaction.UpdateOne(input.MongoUpdateInput)
		} else {
			matched, modified, err = s.engines.MongoUpdateOne(ctx, target, input.MongoUpdateInput)
		}
		return modified, map[string]any{"matchedCount": matched, "modifiedCount": modified}, err
	})
}

// mongoDeleteOn deletes on its own, or inside transaction when it is set.
func (s *Server) mongoDeleteOn(w http.ResponseWriter, r *http.Request, connection domain.Connection, transaction *mongoTxnEntry) {
	var input struct {
		engine.MongoDeleteInput
		Backup bool `json:"backup"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	raw, _ := json.Marshal(input)
	change := mongoChange{kind: sqlguard.Delete, database: input.Database, collection: input.Collection, filter: input.Filter, many: input.Many, backup: input.Backup, statement: string(raw)}
	s.runMongoChange(w, r, connection, transaction, change, func(ctx context.Context, target engine.Connection) (int64, map[string]any, error) {
		var deleted int64
		var err error
		if transaction != nil {
			deleted, err = transaction.transaction.DeleteOne(input.MongoDeleteInput)
		} else {
			deleted, err = s.engines.MongoDeleteOne(ctx, target, input.MongoDeleteInput)
		}
		return deleted, map[string]any{"deletedCount": deleted}, err
	})
}

// mongoChange is what an update and a delete of the documents a filter
// matches have in common.
type mongoChange struct {
	kind                 sqlguard.Kind
	database, collection string
	filter               json.RawMessage
	many, backup         bool
	statement            string
}

// runMongoChange checks the policies, backs the matched documents up when
// asked, then runs the change. A change inside a transaction uses the
// transaction's database and session, for the backup too; run gets no
// connection then.
func (s *Server) runMongoChange(w http.ResponseWriter, r *http.Request, connection domain.Connection, transaction *mongoTxnEntry, change mongoChange, run func(context.Context, engine.Connection) (int64, map[string]any, error)) {
	if change.collection == "" {
		writeError(w, 400, "BAD_REQUEST", "collection is required")
		return
	}
	filter, err := engine.ParseMongoFilter(change.filter)
	if err != nil {
		writeError(w, 400, "BAD_REQUEST", err.Error())
		return
	}
	database := cmp.Or(change.database, connection.Database)
	if transaction != nil {
		database = transaction.database
	}
	// HasWhere reflects the real filter, not a placeholder: a change with no
	// predicate is exactly what the "no UPDATE/DELETE without WHERE"
	// guardrail exists to catch.
	info := nosqlStatement(change.kind, database, change.collection, mongoFilterHasPredicate(filter))
	ctx, target := r.Context(), engine.Connection{}
	if transaction != nil {
		if _, allowed := s.nosqlPolicyAllowed(w, r, connection, info, change.statement); !allowed {
			return
		}
		transaction.mu.Lock()
		defer transaction.mu.Unlock()
	} else {
		var cancel context.CancelFunc
		var allowed bool
		if target, ctx, cancel, allowed = s.nosqlWriteGuard(w, r, connection, database, info, change.statement); !allowed {
			return
		}
		defer cancel()
	}
	identity := identityFromContext(r.Context())
	var annotations Annotations
	if change.backup {
		find := func(input engine.MongoFindInput) ([]json.RawMessage, bool, error) {
			if transaction != nil {
				return transaction.transaction.FindMany(input)
			}
			return s.engines.MongoFind(ctx, target, input)
		}
		annotations = s.mongoCaptureBackup(identity, connection, database, change, find)
		if reason, ok := annotations["backupBlocked"].(string); ok {
			writeError(w, http.StatusConflict, "BACKUP_UNAVAILABLE", reason)
			return
		}
	}
	started := time.Now()
	changed, reply, err := run(ctx, target)
	if err != nil {
		s.discardRowBackup(identity, annotations)
	}
	duration, ok := s.recordOutcome(w, r, connection, change.statement, started, changed, err)
	if !ok {
		return
	}
	reply["durationMs"] = duration
	writeJSON(w, 200, annotations.addTo(reply))
}
