package api

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/policy"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

type exportInput struct {
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	// SQL exports the whole result of one SELECT instead of a table.
	SQL    string `json:"sql"`
	Format string `json:"format"`
}

// exportTable downloads a whole table as CSV or JSON. It runs SELECT * with
// the checks of the editor, so policies, row limits and result hooks apply.
// The file is written to a temporary file first, so a failure part way is
// reported as an error instead of a truncated download.
func (s *Server) exportTable(w http.ResponseWriter, r *http.Request) {
	defer s.holdAwake()()
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	var input exportInput
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Table, input.Schema, input.Database, input.SQL = strings.TrimSpace(input.Table), strings.TrimSpace(input.Schema), strings.TrimSpace(input.Database), strings.TrimSpace(input.SQL)
	if (input.Table == "" && input.SQL == "") || (input.Format != "csv" && input.Format != "json" && input.Format != "sql" && input.Format != "cql" && input.Format != "parquet") {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "a table or a SELECT, and a csv, json, sql, cql or parquet format, are required")
		return
	}
	capabilities := engine.EngineCapabilities(connection.Engine)
	if input.Format == "sql" && !capabilities.SQLExport || input.Format == "cql" && !capabilities.CQLExport || input.Format == "csv" && !capabilities.CSVExport || input.Format == "json" && !capabilities.JSONExport || input.Format == "parquet" && !capabilities.ParquetExport {
		writeError(w, 400, "UNSUPPORTED", strings.ToUpper(input.Format)+" export is not available for this engine")
		return
	}
	identity := identityFromContext(r.Context())
	role, err := s.role(r.Context(), identity.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "role missing")
		return
	}
	if connection.Engine == "cassandra" {
		s.exportCassandra(w, r, connection, role, input)
		return
	}
	if connection.Engine == "mongodb" {
		s.exportMongo(w, r, connection, input)
		return
	}
	sql, name := input.SQL, "query-result"
	// INSERT statements need a table to insert into: the exported table, or a
	// name made from the query's for a query export.
	target := qualifiedTable(connection.Engine, input.Schema, "exported_rows")
	if input.Table != "" {
		target = qualifiedTable(connection.Engine, input.Schema, input.Table)
	}
	if sql == "" {
		sql, name = "SELECT * FROM "+qualifiedTable(connection.Engine, input.Schema, input.Table), fileSlug(input.Table)
	}
	selected, err := s.openGovernedSelect(r.Context(), r, identity, role, connection, input.Database, sql, "export", 30*time.Minute)
	if err != nil {
		if errors.Is(err, errSelectBlocked) {
			writeError(w, http.StatusForbidden, "POLICY_DENIED", strings.TrimPrefix(err.Error(), errSelectBlocked.Error()+": "))
			return
		}
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	defer selected.Close()
	if input.Format == "parquet" {
		exportParquet(w, r, selected, name)
		return
	}
	file, err := os.CreateTemp("", "rowset-export-*")
	if err != nil {
		selected.finish(0, err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the export file could not be created")
		return
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	buffered := bufio.NewWriter(file)
	rows, truncated, err := writeRows(buffered, input.Format, selected.stream, selected.transforms, selected.limit, connection.Engine, target)
	if err == nil {
		err = buffered.Flush()
	}
	selected.finish(rows, err)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the export file could not be read")
		return
	}
	contentType := "text/csv; charset=utf-8"
	switch input.Format {
	case "json":
		contentType = "application/json"
	case "sql":
		contentType = "application/sql"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, name, input.Format))
	w.Header().Set("X-Rowset-Rows", fmt.Sprint(rows))
	if truncated {
		w.Header().Set("X-Rowset-Truncated", "true")
	}
	_, _ = io.Copy(w, file)
}

// exportMongo downloads a whole collection as JSON or CSV, as Compass's
// Export Collection does. It is a read of the collection under the same
// policies as a find; the row limit policy caps it. The file is written to a
// temporary file first, so a failure part way is an error, not a short file.
func (s *Server) exportMongo(w http.ResponseWriter, r *http.Request, connection domain.Connection, input exportInput) {
	if input.Table == "" || input.SQL != "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "MongoDB exports a collection: choose Export on a collection in the schema browser")
		return
	}
	database := input.Database
	if database == "" {
		database = input.Schema
	}
	if database == "" {
		database = connection.Database
	}
	raw, _ := json.Marshal(map[string]any{"export": input.Table, "database": database, "format": input.Format})
	limit, timeout, allowed := s.nosqlReadGuard(w, r, connection, nosqlStatement(sqlguard.Select, database, input.Table, false), string(raw))
	if !allowed {
		return
	}
	target, err := s.engineConnection(r, connection, database)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, timeout, 30*time.Minute)
	defer cancel()
	file, err := os.CreateTemp("", "rowset-export-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the export file could not be created")
		return
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	started := time.Now()
	rows, truncated, err := s.engines.MongoExport(ctx, target, engine.MongoExportInput{Collection: input.Table, Format: input.Format, Limit: limit}, file)
	duration := time.Since(started).Milliseconds()
	if err != nil {
		s.recordActivity(r, connection.ID, string(raw), "error", int64(rows), duration, "", "", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	s.recordActivity(r, connection.ID, string(raw), "success", int64(rows), duration, "", "", auditMeta{decision: "allow"})
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the export file could not be read")
		return
	}
	contentType := map[string]string{"csv": "text/csv; charset=utf-8", "json": "application/json"}[input.Format]
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, fileSlug(input.Table), input.Format))
	w.Header().Set("X-Rowset-Rows", fmt.Sprint(rows))
	if truncated {
		w.Header().Set("X-Rowset-Truncated", "true")
	}
	_, _ = io.Copy(w, file)
}

func exportParquet(w http.ResponseWriter, r *http.Request, selected *governedSelect, name string) {
	directory, err := os.MkdirTemp("", "rowset-parquet-*")
	if err != nil {
		selected.finish(0, err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the export directory could not be created")
		return
	}
	defer os.RemoveAll(directory)
	path := filepath.Join(directory, "result.parquet")
	rows, truncated, err := engine.WriteDuckDBParquet(r.Context(), path, selected.stream, selected.transforms, selected.limit)
	selected.finish(rows, err)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the export file could not be read")
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/vnd.apache.parquet")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.parquet"`, name))
	w.Header().Set("X-Rowset-Rows", fmt.Sprint(rows))
	if truncated {
		w.Header().Set("X-Rowset-Truncated", "true")
	}
	_, _ = io.Copy(w, file)
}

func (s *Server) exportCassandra(w http.ResponseWriter, r *http.Request, connection domain.Connection, role AccessRole, input exportInput) {
	keyspace := input.Schema
	if keyspace == "" {
		keyspace = input.Database
	}
	if keyspace == "" {
		keyspace = connection.Database
	}
	if keyspace == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "a keyspace is required for Cassandra export")
		return
	}
	if input.Format == "cql" && (input.Table == "" || input.SQL != "") {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "CQL INSERT export requires a base table")
		return
	}
	quote := func(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
	query, name := input.SQL, "query-result"
	if query == "" {
		selectClause := "SELECT * FROM "
		if input.Format == "cql" {
			selectClause = "SELECT JSON * FROM "
		}
		query, name = selectClause+quote(keyspace)+"."+quote(input.Table), fileSlug(input.Table)
	}
	info, err := sqlguard.ParseCQL(query)
	if err != nil || info.Kind != sqlguard.Select {
		writeError(w, 400, "BAD_REQUEST", "export requires one CQL SELECT")
		return
	}
	identity := identityFromContext(r.Context())
	disabled, enabled, limit, timeout, err := s.resolvePolicies(r, identity, connection)
	if err != nil {
		writeError(w, 500, "INTERNAL", "policies unavailable")
		return
	}
	decision := policy.Evaluate(policy.Input{Statement: info, Role: role.Name, ReadOnly: role.ReadOnly || connection.ReadOnly, Environment: connection.Environment, Disabled: disabled, Enabled: enabled})
	if decision.Effect != policy.Allow {
		writePolicyError(w, 403, "POLICY_DENIED", decision, nil)
		return
	}
	if limit <= 0 || limit > 10000 {
		limit = 10000
	}
	target, err := s.engineConnection(r, connection, keyspace)
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, timeout, 30*time.Minute)
	defer cancel()
	if input.Format == "cql" {
		if err := s.engines.ValidateCassandraCQLExport(ctx, target, keyspace, input.Table); err != nil {
			if errors.Is(err, engine.ErrCQLExportUnsupported) {
				writeError(w, http.StatusBadRequest, "UNSUPPORTED", err.Error())
			} else {
				writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
			}
			return
		}
	}
	result, err := s.engines.CassandraQuery(ctx, target, engine.CassandraQueryInput{Keyspace: keyspace, Query: query, Limit: limit})
	if err != nil {
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	var output bytes.Buffer
	switch input.Format {
	case "json":
		objects := make([]map[string]any, 0, len(result.Rows))
		for _, row := range result.Rows {
			object := map[string]any{}
			for i, column := range result.Columns {
				object[column] = row[i]
			}
			objects = append(objects, object)
		}
		_ = json.NewEncoder(&output).Encode(objects)
	case "csv":
		output.WriteString("\ufeff") // as every other CSV export, for Excel
		writer := csv.NewWriter(&output)
		_ = writer.Write(result.Columns)
		for _, row := range result.Rows {
			values := make([]string, len(row))
			for i, value := range row {
				values[i] = cassandraCSVCell(value)
			}
			_ = writer.Write(values)
		}
		writer.Flush()
	case "cql":
		if err := writeCassandraCQL(&output, keyspace, input.Table, result.Rows, result.Truncated); err != nil {
			writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
			return
		}
	}
	contentType := map[string]string{"csv": "text/csv; charset=utf-8", "json": "application/json", "cql": "text/plain; charset=utf-8"}[input.Format]
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, name, input.Format))
	w.Header().Set("X-Rowset-Rows", fmt.Sprint(len(result.Rows)))
	if result.Truncated {
		w.Header().Set("X-Rowset-Truncated", "true")
	}
	_, _ = w.Write(output.Bytes())
}

// cassandraCSVCell writes NULL as an empty cell, as the SQL exports do, and
// collections, tuples and UDTs as JSON rather than Go's "[a b]"/"map[k:v]".
func cassandraCSVCell(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case time.Time:
		return v.Format(time.RFC3339Nano)
	}
	kind := reflect.ValueOf(value).Kind()
	if kind == reflect.Slice || kind == reflect.Map {
		if encoded, err := json.Marshal(value); err == nil {
			return string(encoded)
		}
	}
	return fmt.Sprint(value)
}

// SELECT JSON produces Cassandra's own type-correct representation, including
// blobs, UUIDs, collections and UDTs. Reusing it in INSERT JSON avoids guessing
// a CQL literal from the JSON-safe values returned to the editor.
func writeCassandraCQL(out *bytes.Buffer, keyspace, table string, rows [][]any, truncated bool) error {
	quote := func(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
	target := quote(keyspace) + "." + quote(table)
	var body bytes.Buffer
	for index, row := range rows {
		if len(row) != 1 {
			return fmt.Errorf("Cassandra returned %d columns for JSON row %d", len(row), index+1)
		}
		value, ok := row[0].(string)
		if !ok {
			return fmt.Errorf("Cassandra returned a non-text JSON row %d", index+1)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal([]byte(value), &object); err != nil || object == nil {
			return fmt.Errorf("Cassandra returned invalid JSON for row %d", index+1)
		}
		fmt.Fprintf(&body, "INSERT INTO %s JSON '%s' DEFAULT UNSET;\n", target, strings.ReplaceAll(value, "'", "''"))
	}
	out.WriteString("-- Cassandra CQL INSERT JSON export. TTL and write timestamps are not preserved.\n")
	if truncated {
		out.WriteString("-- Truncated at the configured row limit; this is not a complete table backup.\n")
	}
	_, _ = body.WriteTo(out)
	return nil
}
