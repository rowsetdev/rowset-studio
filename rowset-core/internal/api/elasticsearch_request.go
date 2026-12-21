package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// elasticsearchRequest runs a Kibana Dev Tools style request - "GET
// /orders/_search", "POST /orders/_update/7", "PUT /orders/_mapping" -
// through the guardrails the document browser uses: reads are reads and a
// search is capped at the read limit, a request on one document is backed
// up first, _delete_by_query without a query is a DELETE without WHERE,
// deleting an index is a DROP, mapping and settings changes are DDL, and
// cluster administration is not run.
func (s *Server) elasticsearchRequest(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	if connection.Engine != "elasticsearch" {
		writeError(w, 400, "UNSUPPORTED", "this connection is not an Elasticsearch connection")
		return
	}
	var input struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Body   json.RawMessage `json:"body"`
		// Text is a body that is not one JSON value: _bulk and _msearch NDJSON.
		Text   string `json:"text"`
		Backup bool   `json:"backup"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	body := []byte(input.Text)
	if len(input.Body) > 0 && string(input.Body) != "null" {
		body = input.Body
	}
	request, err := engine.ParseElasticsearchRequest(input.Method, input.Path, body)
	if err != nil {
		writeError(w, 400, "UNSUPPORTED_REQUEST", err.Error())
		return
	}
	database := connection.Database
	if database == "" {
		database = "elasticsearch"
	}
	object := request.Index
	if object == "" {
		object = "_cluster"
	}
	statement := request.Method + " /" + request.Path
	if request.Query != "" {
		statement += "?" + request.Query
	}
	if len(body) > 0 {
		statement += "\n" + string(body)
	}
	info := nosqlStatement(request.Kind, database, object, request.HasWhere)
	info.IsDrop = request.IsDrop
	if request.Kind == sqlguard.Select {
		limit, timeout, allowed := s.nosqlReadGuard(w, r, connection, info, statement)
		if !allowed {
			return
		}
		capped := false
		if request.Search {
			if request.Body, capped, err = engine.LimitElasticsearchSearch(request.Body, limit); err != nil {
				writeError(w, 400, "BAD_REQUEST", err.Error())
				return
			}
			var cappedQuery bool
			request.Query, cappedQuery = engine.LimitElasticsearchSearchQuery(request.Query, limit)
			capped = capped || cappedQuery
		}
		target, err := s.engineConnection(r, connection, database)
		if err != nil {
			writeError(w, 502, "EXEC_ERROR", err.Error())
			return
		}
		ctx, cancel := withConnectionTimeout(r, connection, timeout, 10*time.Minute)
		defer cancel()
		s.finishElasticsearchRequest(w, r, ctx, connection, target, request, statement, capped, nil)
		return
	}
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, statement)
	if !run {
		return
	}
	defer cancel()
	var annotated Annotations
	if input.Backup {
		switch {
		case request.DocID != "" && !strings.ContainsAny(request.Index, "*,"):
			kind := "update"
			if request.Kind == sqlguard.Delete {
				kind = "delete"
			}
			docID, _ := url.PathUnescape(request.DocID)
			annotated = s.elasticsearchCaptureBackup(ctx, identityFromContext(r.Context()), connection, target, database, request.Index, docID, kind, statement)
		case request.Kind == sqlguard.Insert:
		default:
			annotated = Annotations{"backupSkipped": "requests on several documents, or on an index, are not backed up"}
		}
	}
	s.finishElasticsearchRequest(w, r, ctx, connection, target, request, statement, false, annotated)
}

func (s *Server) finishElasticsearchRequest(w http.ResponseWriter, r *http.Request, ctx context.Context, connection domain.Connection, target engine.Connection, request engine.ElasticsearchRequest, statement string, truncated bool, annotated Annotations) {
	identity := identityFromContext(r.Context())
	started := time.Now()
	status, contentType, data, err := s.engines.ElasticsearchRequest(ctx, target, request)
	duration := time.Since(started).Milliseconds()
	if err == nil && request.Method == http.MethodHead {
		// HEAD answers with a status only: 404 is "does not exist", not a failure.
		data, contentType = []byte(fmt.Sprintf(`{"exists":%t}`, status < 300)), "application/json"
	} else if err == nil && status >= 400 {
		err = elasticsearchStatusError(status, data)
	}
	if err != nil {
		s.discardRowBackup(identity, annotated)
		s.recordActivity(r, connection.ID, statement, "error", 0, duration, "", "", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	s.recordActivity(r, connection.ID, statement, "success", 1, duration, "", "", auditMeta{decision: "allow"})
	response := map[string]any{"status": status, "durationMs": duration}
	if json.Valid(data) && !strings.HasPrefix(contentType, "text/") {
		response["result"] = json.RawMessage(data)
	} else {
		response["text"] = string(data)
	}
	if truncated {
		response["truncated"] = true
	}
	writeJSON(w, 200, annotated.addTo(response))
}

// elasticsearchStatusError turns an error response into one line:
// "404 index_not_found_exception: no such index [orders]".
func elasticsearchStatusError(status int, data []byte) error {
	var parsed struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &parsed) == nil && len(parsed.Error) > 0 {
		var detail struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(parsed.Error, &detail) == nil && detail.Type != "" {
			return fmt.Errorf("elasticsearch %d %s: %s", status, detail.Type, detail.Reason)
		}
		var text string
		if json.Unmarshal(parsed.Error, &text) == nil {
			return fmt.Errorf("elasticsearch %d: %s", status, text)
		}
	}
	text := strings.TrimSpace(string(data))
	if len(text) > 500 {
		text = text[:500] + "…"
	}
	if text == "" {
		text = http.StatusText(status)
	}
	return fmt.Errorf("elasticsearch %d: %s", status, text)
}
