package api

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

func (s *Server) connectionSchema(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	target, err := s.metadataEngineConnection(r.Context(), connection, strings.TrimSpace(r.URL.Query().Get("database")))
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, 0, 60*time.Second)
	defer cancel()
	refresh := r.URL.Query().Get("refresh") == "1"
	if !refresh {
		if cached, cacheErr := s.store.SchemaSnapshot(r.Context(), connection.ID, target.Database); cacheErr == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(cached)
			return
		} else if !errors.Is(cacheErr, store.ErrNotFound) {
			s.logger.Warn("read schema snapshot", "connection_id", connection.ID, "database", target.Database, "error", cacheErr)
		}
	}
	schema, err := s.engines.CachedSchema(ctx, target, refresh)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	body := schemaJSON(schema)
	if encoded, encodeErr := json.Marshal(body); encodeErr == nil {
		if cacheErr := s.store.PutSchemaSnapshot(r.Context(), connection.ID, target.Database, encoded); cacheErr != nil {
			s.logger.Warn("save schema snapshot", "connection_id", connection.ID, "database", target.Database, "error", cacheErr)
		}
	}
	writeJSON(w, http.StatusOK, body)
}

// refreshConnectionSchema forgets the cached schema of every database on the
// connection, for when objects were changed from another tool.
func (s *Server) refreshConnectionSchema(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	s.engines.InvalidateSchema(connection.ID)
	_ = s.store.DeleteSchemaSnapshots(r.Context(), connection.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listDatabases(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	target, err := s.metadataEngineConnection(r.Context(), connection, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, 0, 60*time.Second)
	defer cancel()
	databases, err := s.engines.Databases(ctx, target)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"databases": databases})
}

func schemaJSON(schema engine.Schema) map[string]any {
	type schemaNode struct {
		Tables, Views      []map[string]any
		Routines, Triggers []map[string]any
		Sequences, Objects []map[string]any
	}
	bySchema := map[string]*schemaNode{}
	names := make([]string, 0)
	node := func(name string) *schemaNode {
		if bySchema[name] == nil {
			empty := []map[string]any{}
			bySchema[name] = &schemaNode{empty, empty, empty, empty, empty, empty}
			names = append(names, name)
		}
		return bySchema[name]
	}
	for key, columns := range schema.Tables {
		schemaName, tableName := "default", key
		if index := strings.Index(key, "."); index >= 0 {
			schemaName, tableName = key[:index], key[index+1:]
		}
		if len(columns) > 0 {
			schemaName, tableName = columns[0].Schema, columns[0].Table
		}
		parent := node(schemaName)
		columnJSON := make([]map[string]any, 0, len(columns))
		for _, column := range columns {
			value := map[string]any{"name": column.Name, "dataType": column.DataType, "nullable": column.Nullable, "pk": column.PrimaryKey}
			value["default"] = column.Default
			value["generated"] = column.Generated
			value["comment"] = column.Comment
			if column.References != "" {
				value["references"] = column.References
			}
			columnJSON = append(columnJSON, value)
		}
		entry := map[string]any{"name": tableName, "columns": columnJSON, "indexes": schema.Indexes[key]}
		if schema.Views[key] {
			entry["materialized"] = schema.Materialized[key]
			parent.Views = append(parent.Views, entry)
		} else {
			parent.Tables = append(parent.Tables, entry)
		}
	}
	for _, routine := range schema.Routines {
		parent := node(cmp.Or(routine.Schema, "default"))
		parent.Routines = append(parent.Routines, map[string]any{"name": routine.Name, "kind": routine.Kind, "arguments": routine.Arguments, "table": routine.Table})
	}
	for _, object := range schema.Objects {
		parent := node(cmp.Or(object.Schema, "default"))
		parent.Objects = append(parent.Objects, map[string]any{"name": object.Name, "kind": object.Kind, "detail": object.Detail})
	}
	for _, trigger := range schema.Triggers {
		parent := node(cmp.Or(trigger.Schema, "default"))
		parent.Triggers = append(parent.Triggers, map[string]any{"name": trigger.Name, "table": trigger.Table, "timing": trigger.Timing, "event": trigger.Event})
	}
	for _, sequence := range schema.Sequences {
		parent := node(cmp.Or(sequence.Schema, "default"))
		parent.Sequences = append(parent.Sequences, map[string]any{"name": sequence.Name})
	}
	sort.Strings(names)
	output := make([]map[string]any, 0, len(names))
	for _, name := range names {
		node := bySchema[name]
		output = append(output, map[string]any{"name": name, "objects": node.Objects, "tables": node.Tables, "views": node.Views, "routines": node.Routines, "triggers": node.Triggers, "sequences": node.Sequences})
	}
	warnings := schema.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	return map[string]any{"schemas": output, "warnings": warnings}
}
