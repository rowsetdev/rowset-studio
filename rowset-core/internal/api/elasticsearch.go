package api

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func (s *Server) elasticsearchSearch(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, elasticsearchEngines)
	if !ok {
		return
	}
	var input engine.ElasticsearchSearchInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Index = strings.TrimSpace(input.Index)
	if input.Index == "" || strings.ContainsAny(input.Index, "\x00\r\n") {
		writeError(w, 400, "BAD_REQUEST", "index is required")
		return
	}
	if input.Size == 0 {
		input.Size = 100
	}
	if input.Size < 1 || input.Size > 10000 {
		writeError(w, 400, "BAD_REQUEST", "size must be between 1 and 10000")
		return
	}
	database := cmp.Or(connection.Database, "elasticsearch")
	hasQuery := len(input.Query) > 0 && strings.TrimSpace(string(input.Query)) != "{}" || len(input.SearchAfter) > 0 || len(input.Aggs) > 0
	info := nosqlObjects(sqlguard.Select, database, engine.ElasticsearchNames(input.Index, input.Query, input.Aggs), hasQuery)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlRead(w, r, connection, database, info, string(raw), &input.Size, 10*time.Minute)
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	result, err := s.engines.ElasticsearchSearch(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, int64(len(result.Documents)), err)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"documents": result.Documents, "truncated": result.Truncated, "aggregations": result.Aggregations, "searchAfter": result.SearchAfter, "durationMs": duration, "limit": input.Size})
}

func (s *Server) elasticsearchIndex(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, elasticsearchEngines)
	if !ok {
		return
	}
	var input engine.ElasticsearchIndexInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Index, input.ID = strings.TrimSpace(input.Index), strings.TrimSpace(input.ID)
	if input.Index == "" || input.ID == "" {
		writeError(w, 400, "BAD_REQUEST", "index and id are required")
		return
	}
	database := cmp.Or(connection.Database, "elasticsearch")
	// Always targets exactly one document by id, index or replace.
	info := nosqlObjects(sqlguard.Update, database, engine.ElasticsearchNames(input.Index), true)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	id, err := s.engines.ElasticsearchIndex(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, 1, err)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "durationMs": duration})
}

// elasticsearchBulkIndex is elasticsearchIndex for several documents in one
// _bulk request (up to 10,000), the same "no bulk APIs" limit row backups
// and CSV import use.
func (s *Server) elasticsearchBulkIndex(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, elasticsearchEngines)
	if !ok {
		return
	}
	var input engine.ElasticsearchBulkIndexInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Index = strings.TrimSpace(input.Index)
	if input.Index == "" {
		writeError(w, 400, "BAD_REQUEST", "index is required")
		return
	}
	if len(input.Documents) == 0 {
		writeError(w, 400, "BAD_REQUEST", "at least one document is required")
		return
	}
	if len(input.Documents) > 10000 {
		writeError(w, 400, "BAD_REQUEST", "at most 10000 documents can be indexed at once")
		return
	}
	database := cmp.Or(connection.Database, "elasticsearch")
	info := nosqlObjects(sqlguard.Insert, database, engine.ElasticsearchNames(input.Index), false)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	result, err := s.engines.ElasticsearchBulkIndex(ctx, target, input)
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, int64(len(result.IDs)), err)
	if !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"ids": result.IDs, "errors": result.Errors, "durationMs": duration})
}

func (s *Server) elasticsearchUpdate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		engine.ElasticsearchUpdateInput
		Backup bool `json:"backup"`
	}
	s.elasticsearchChange(w, r, sqlguard.Update, &input, &input.Index, &input.ID, &input.Backup, func(ctx context.Context, target engine.Connection) error {
		return s.engines.ElasticsearchUpdate(ctx, target, input.ElasticsearchUpdateInput)
	})
}

func (s *Server) elasticsearchDelete(w http.ResponseWriter, r *http.Request) {
	var input struct {
		engine.ElasticsearchDeleteInput
		Backup bool `json:"backup"`
	}
	s.elasticsearchChange(w, r, sqlguard.Delete, &input, &input.Index, &input.ID, &input.Backup, func(ctx context.Context, target engine.Connection) error {
		return s.engines.ElasticsearchDelete(ctx, target, input.ElasticsearchDeleteInput)
	})
}

// elasticsearchChange updates or deletes one document by id: decode input,
// check the policies, back the document up when asked, then run. index, id
// and backup point into input, which is filled here.
func (s *Server) elasticsearchChange(w http.ResponseWriter, r *http.Request, kind sqlguard.Kind, input any, index, id *string, backup *bool, run func(context.Context, engine.Connection) error) {
	connection, ok := s.familyConnection(w, r, elasticsearchEngines)
	if !ok {
		return
	}
	if !decodeJSON(w, r, input) {
		return
	}
	*index, *id = strings.TrimSpace(*index), strings.TrimSpace(*id)
	if *index == "" || *id == "" {
		writeError(w, 400, "BAD_REQUEST", "index and id are required")
		return
	}
	database := cmp.Or(connection.Database, "elasticsearch")
	info := nosqlObjects(kind, database, engine.ElasticsearchNames(*index), true)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, allowed := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !allowed {
		return
	}
	defer cancel()
	identity := identityFromContext(r.Context())
	var annotations Annotations
	if *backup {
		annotations = s.elasticsearchCaptureBackup(ctx, identity, connection, target, database, *index, *id, backupKind(kind), string(raw))
	}
	started := time.Now()
	err := run(ctx, target)
	if err != nil {
		s.discardRowBackup(identity, annotations)
	}
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, 1, err)
	if !ok {
		return
	}
	writeJSON(w, 200, annotations.addTo(map[string]any{"durationMs": duration}))
}
