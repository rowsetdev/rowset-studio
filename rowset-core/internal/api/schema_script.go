package api

import (
	"net/http"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
)

func (s *Server) connectionSchemaScript(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	if connection.ReadOnly {
		writeError(w, 403, "READ_ONLY", "management scripts are unavailable on read-only connections")
		return
	}
	var input engine.SchemaScriptInput
	if !decodeJSON(w, r, &input) {
		return
	}
	sql, err := engine.SchemaScript(connection.Engine, input)
	if err != nil {
		writeError(w, 400, "BAD_REQUEST", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"sql": sql})
}
