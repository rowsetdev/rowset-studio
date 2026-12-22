package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// mongoExplain returns the plan of a find or aggregate in the shape of
// /explain, so Studio's Plan view draws it. With analyze the query runs
// (executionStats), so it passes the same read policies as running it.
func (s *Server) mongoExplain(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
		return
	}
	var input engine.MongoExplainInput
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
	scoped := true
	if len(input.Pipeline) == 0 {
		filter, err := engine.ParseMongoFilter(input.Filter)
		if err != nil {
			writeError(w, 400, "BAD_REQUEST", err.Error())
			return
		}
		scoped = mongoFilterHasPredicate(filter)
	} else if _, err := engine.ValidateMongoPipeline(input.Pipeline); err != nil {
		writeError(w, 400, "BAD_REQUEST", err.Error())
		return
	}
	database := input.Database
	if database == "" {
		database = connection.Database
	}
	info := nosqlStatement(sqlguard.Select, database, input.Collection, scoped)
	raw, _ := json.Marshal(input)
	limit, timeout, allowed := s.nosqlReadGuard(w, r, connection, info, string(raw))
	if !allowed {
		return
	}
	if limit > 0 && limit < input.Limit {
		input.Limit = limit
	}
	target, err := s.engineConnection(r, connection, database)
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, timeout, 10*time.Minute)
	defer cancel()
	started := time.Now()
	plan, err := s.engines.MongoExplain(ctx, target, input)
	duration := time.Since(started).Milliseconds()
	if err != nil {
		s.recordActivity(r, connection.ID, string(raw), "error", 0, duration, "", "", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	s.recordActivity(r, connection.ID, string(raw), "success", 0, duration, "", "", auditMeta{decision: "allow"})
	writeJSON(w, 200, map[string]any{"engine": "mongodb", "format": "json", "analyzed": input.Analyze, "plan": string(plan)})
}
