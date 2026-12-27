package api

import (
	"cmp"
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
	} else {
		pipeline, err := engine.ValidateMongoPipeline(input.Pipeline)
		if err != nil {
			writeError(w, 400, "BAD_REQUEST", err.Error())
			return
		}
		scoped = mongoPipelineHasPredicate(pipeline)
	}
	database := cmp.Or(input.Database, connection.Database)
	info := nosqlStatement(sqlguard.Select, database, input.Collection, scoped)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlRead(w, r, connection, database, info, string(raw), &input.Limit, 10*time.Minute)
	if !run {
		return
	}
	defer cancel()
	started := time.Now()
	plan, err := s.engines.MongoExplain(ctx, target, input)
	if _, ok := s.recordOutcome(w, r, connection, string(raw), started, 0, err); !ok {
		return
	}
	writeJSON(w, 200, map[string]any{"engine": "mongodb", "format": "json", "analyzed": input.Analyze, "plan": string(plan)})
}
