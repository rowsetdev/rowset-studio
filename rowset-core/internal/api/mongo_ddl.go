package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// mongoCollectionDDL creates and drops indexes and collections - Compass's
// index tab and its collection buttons - as DDL under the same policies as
// SQL: dropIndex and drop are DROPs, refused while "no DROP" is on.
func (s *Server) mongoCollectionDDL(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	if connection.Engine != "mongodb" {
		writeError(w, 400, "UNSUPPORTED", "this connection is not a MongoDB connection")
		return
	}
	var input engine.MongoCollectionDDLInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Collection = strings.TrimSpace(input.Collection)
	if err := engine.ValidateMongoCollectionDDL(input); err != nil {
		writeError(w, 400, "BAD_REQUEST", err.Error())
		return
	}
	database := input.Database
	if database == "" {
		database = connection.Database
	}
	info := nosqlStatement(sqlguard.DDL, database, input.Collection, false)
	info.IsDrop = engine.MongoDDLIsDrop(input.Operation)
	raw, _ := json.Marshal(input)
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	input.Database = database
	started := time.Now()
	result, err := s.engines.MongoCollectionDDL(ctx, target, input)
	duration := time.Since(started).Milliseconds()
	if err != nil {
		s.recordActivity(r, connection.ID, string(raw), "error", 0, duration, "", "", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	s.recordActivity(r, connection.ID, string(raw), "success", 0, duration, "", "", auditMeta{decision: "allow"})
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "durationMs": duration})
}
