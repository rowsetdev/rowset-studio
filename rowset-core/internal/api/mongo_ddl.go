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

// mongoCollectionDDL creates and drops indexes and collections - Compass's
// index tab and its collection buttons - as DDL under the same policies as
// SQL: dropIndex and drop are DROPs, refused while "no DROP" is on.
func (s *Server) mongoCollectionDDL(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.familyConnection(w, r, mongoEngines)
	if !ok {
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
	database := cmp.Or(input.Database, connection.Database)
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
	duration, ok := s.recordOutcome(w, r, connection, string(raw), started, 0, err)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "durationMs": duration})
}
