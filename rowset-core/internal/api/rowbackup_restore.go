package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func restoreLiteral(engineName string, value backupValue) string {
	engineName = strings.ToLower(engineName)
	switch value.Kind {
	case "null":
		return "NULL"
	case "bool":
		if engine.PostgresFamily(engineName) || engineName == "duckdb" {
			return strings.ToUpper(value.Value)
		}
		if value.Value == "true" {
			return "1"
		}
		return "0"
	case "num":
		return value.Value
	case "bytes":
		// ::bytea so a restore's literal keeps its type where PostgreSQL
		// would otherwise read it as text.
		if engineName == "postgres" || engineName == "cockroachdb" {
			return hexLiteral(engineName, value.Value) + "::bytea"
		}
		return hexLiteral(engineName, value.Value)
	default:
		return importLiteral(engineName, value.Value)
	}
}

func nameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[strings.ToLower(name)] = true
	}
	return set
}

// restorePlan returns the statements that put the backed-up rows back: the
// old values for an UPDATE, the deleted rows for a DELETE. identityInsert
// means SQL Server must allow explicit identity values while they run.
// For an UPDATE backup, probes[i] selects the row statements[i] restores, so
// a restore that matches no row can tell a row whose values are already
// restored from one that no longer exists under its backed-up key.
func restorePlan(engineName string, item store.RowBackup, payload rowBackupPayload) (statements, probes []string, identityInsert bool) {
	table := qualifiedTable(engineName, item.Schema, item.Table)
	generated, identity, key := nameSet(payload.Generated), nameSet(payload.Identity), nameSet(payload.Key)
	var writable []int
	for index, column := range payload.Columns {
		if !generated[strings.ToLower(column)] {
			writable = append(writable, index)
		}
	}
	quoted := func(index int) string { return quoteSQLIdentifier(engineName, payload.Columns[index]) }
	sqlServer := strings.EqualFold(engineName, "mssql") || strings.EqualFold(engineName, "sqlserver")
	value := func(row []backupValue, index int) string {
		if index >= len(row) {
			return "NULL"
		}
		literal := restoreLiteral(engineName, row[index])
		// A multi-row VALUES list gives each column one type, which would turn
		// every sql_variant value into the first row's type.
		if sqlServer && row[index].Kind != "null" && index < len(payload.Types) && payload.Types[index] == "SQL_VARIANT" {
			return "CAST(" + literal + " AS sql_variant)"
		}
		return literal
	}
	if item.Kind == "delete" {
		names := make([]string, len(writable))
		usesIdentity := false
		for position, index := range writable {
			names[position] = quoted(index)
			usesIdentity = usesIdentity || identity[strings.ToLower(payload.Columns[index])]
		}
		prefix := "INSERT INTO " + table + " (" + strings.Join(names, ", ") + ")"
		if usesIdentity && payload.IdentityAlways && strings.EqualFold(engineName, "postgres") {
			prefix += " OVERRIDING SYSTEM VALUE"
		}
		identityInsert = usesIdentity && (strings.EqualFold(engineName, "mssql") || strings.EqualFold(engineName, "sqlserver"))
		for start := 0; start < len(payload.Rows); start += 100 {
			var statement strings.Builder
			statement.WriteString(prefix + " VALUES\n")
			for offset, row := range payload.Rows[start:min(start+100, len(payload.Rows))] {
				if offset > 0 {
					statement.WriteString(",\n")
				}
				values := make([]string, len(writable))
				for position, index := range writable {
					values[position] = value(row, index)
				}
				statement.WriteString("  (" + strings.Join(values, ", ") + ")")
			}
			statements = append(statements, statement.String())
		}
		return statements, nil, identityInsert
	}
	for _, row := range payload.Rows {
		var assignments, conditions []string
		for _, index := range writable {
			name := strings.ToLower(payload.Columns[index])
			switch {
			case key[name]:
				if index < len(row) && row[index].Kind == "null" {
					conditions = append(conditions, quoted(index)+" IS NULL")
				} else {
					conditions = append(conditions, quoted(index)+" = "+value(row, index))
				}
			case !identity[name]:
				assignments = append(assignments, quoted(index)+" = "+value(row, index))
			}
		}
		if len(assignments) > 0 && len(conditions) > 0 {
			where := " WHERE " + strings.Join(conditions, " AND ")
			statements = append(statements, "UPDATE "+table+" SET "+strings.Join(assignments, ", ")+where)
			probes = append(probes, "SELECT 1 FROM "+table+where)
		}
	}
	return statements, probes, false
}

// restoreSQL is the restore as a script to review in the editor.
func restoreSQL(engineName string, item store.RowBackup, payload rowBackupPayload) string {
	table := qualifiedTable(engineName, item.Schema, item.Table)
	statements, _, identityInsert := restorePlan(engineName, item, payload)
	var out strings.Builder
	fmt.Fprintf(&out, "-- Restores %d row(s) of %s backed up before this %s:\n", item.Rows, table, strings.ToUpper(item.Kind))
	for _, line := range strings.Split(strings.TrimSpace(payload.Statement), "\n") {
		out.WriteString("--   " + line + "\n")
	}
	if identityInsert {
		out.WriteString("-- " + table + " has an identity column, so these INSERTs need IDENTITY_INSERT, which the editor cannot turn on.\n-- Use Restore in Activity → Row backups instead; it runs them in one transaction.\n")
	}
	if item.Kind == "update" {
		out.WriteString("-- Only the columns that statement wrote are put back, so a later change to any other column of these rows stays.\n")
	}
	out.WriteString("-- Review before running. In manual commit mode nothing is saved until you press Commit.\n\n")
	for _, statement := range statements {
		out.WriteString(statement + ";\n")
	}
	return out.String()
}

// applyRowBackup puts the backed-up rows back in one transaction. Each
// statement passes the same policies as in the editor.
func (s *Server) applyRowBackup(w http.ResponseWriter, r *http.Request) {
	defer s.holdAwake()()
	identity := identityFromContext(r.Context())
	item, err := s.reachableRowBackup(r.Context(), identity, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "row backup not found")
		return
	}
	// Putting a DELETE's rows back twice inserts them twice wherever no key
	// stops it, so a backup restored once is restored again only on request.
	if item.RestoredAt != "" && r.URL.Query().Get("again") != "1" {
		writeError(w, http.StatusConflict, "ALREADY_RESTORED", "this backup was already restored on "+item.RestoredAt+"; restoring it again could put its rows back a second time")
		return
	}
	recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	w = recorder
	defer func() {
		if recorder.status == http.StatusOK {
			_ = s.store.MarkRowBackupRestored(context.Background(), item.ID, time.Now().UTC().Format(time.RFC3339))
		}
	}()
	connection, err := s.store.Connection(r.Context(), item.ConnectionID)
	if err != nil || connection.OrgID != identity.OrgID {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "the connection no longer exists")
		return
	}
	role, err := s.role(r.Context(), identity.UserID)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "role missing")
		return
	}
	if !s.canUseConnection(r.Context(), identity, connection) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "you no longer have access to this connection")
		return
	}
	// The stored payload's shape is engine-specific (rowBackupPayload's SQL
	// columns/rows vs mongoBackupPayload's whole documents), so which decoder
	// runs must be chosen before either one touches the ciphertext.
	switch connection.Engine {
	case "mongodb":
		s.applyMongoRowBackup(w, r, connection, item)
		return
	case "cassandra":
		s.applyCassandraRowBackup(w, r, identity, connection, item)
		return
	case "redis", "valkey":
		s.applyRedisRowBackup(w, r, connection, item)
		return
	case "elasticsearch":
		s.applyElasticsearchRowBackup(w, r, connection, item)
		return
	}
	payload, err := s.openRowBackup(item)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the backup could not be read")
		return
	}
	statements, probes, identityInsert := restorePlan(connection.Engine, item, payload)
	if len(statements) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"rows": 0})
		return
	}
	rules, err := s.statementRules(r, identity, role, connection)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "governance rules unavailable")
		return
	}
	var first sqlguard.Info
	for index, statement := range statements {
		info, err := sqlguard.Parse(statement)
		if err != nil {
			writeError(w, http.StatusBadRequest, "PARSE_ERROR", err.Error())
			return
		}
		if index == 0 {
			first = info
		}
		if _, ok := rules.allow(w, info, statement, sqlFingerprint); !ok {
			return
		}
	}
	primary := "primary"
	target, _, err := s.routedEngineConnection(r.Context(), identity, connection, item.Database, &primary, &first)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, rules.timeout, 10*time.Minute)
	defer cancel()
	started := time.Now()
	transaction, err := s.engines.Begin(ctx, target)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = transaction.Rollback()
		}
	}()
	table := qualifiedTable(connection.Engine, item.Schema, item.Table)
	if identityInsert {
		statements = append(append([]string{"SET IDENTITY_INSERT " + table + " ON"}, statements...), "SET IDENTITY_INSERT "+table+" OFF")
	}
	for index, statement := range statements {
		result, err := transaction.Execute(ctx, statement, 0)
		if err != nil {
			writeStatementError(w, err, statement, nil)
			return
		}
		// MySQL counts only changed rows, so a zero count is checked against
		// the row itself before the restore is refused.
		if index < len(probes) && result.RowsAffected == 0 {
			found, err := transaction.Execute(ctx, probes[index], 1)
			if err != nil {
				writeStatementError(w, err, probes[index], nil)
				return
			}
			if len(found.Rows) == 0 {
				writeError(w, http.StatusConflict, "RESTORE_ROW_MISSING", "a backed-up row no longer exists under its original key (it was deleted, or the update changed its key); nothing was restored. Open the Script to restore it by hand.")
				return
			}
		}
	}
	if err := transaction.Commit(); err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", "the restore could not be committed: "+err.Error())
		return
	}
	committed = true
	normalized, hash := sqlguard.Normalize(first)
	s.recordActivity(r, connection.ID, fmt.Sprintf("-- Row backup restore: %d row(s) of %s\n%s", item.Rows, table, first.Raw), "success", item.Rows, elapsedMilliseconds(started), normalized, hash, auditMeta{decision: "allow", command: true})
	writeJSON(w, http.StatusOK, map[string]any{"rows": item.Rows})
}

// rowBackupScript writes a backup out as text to review, in the language of
// the engine it came from.
func (s *Server) rowBackupScript(engineName string, item store.RowBackup) (string, error) {
	switch engineName {
	case "mongodb":
		return backupScript(s, item, mongoRestoreScript)
	case "cassandra":
		return backupScript(s, item, cassandraRestoreScript)
	case "redis", "valkey":
		return backupScript(s, item, redisRestoreScript)
	case "elasticsearch":
		return backupScript(s, item, elasticsearchRestoreScript)
	}
	return backupScript(s, item, func(item store.RowBackup, payload rowBackupPayload) string {
		return restoreSQL(engineName, item, payload)
	})
}

func backupScript[T backupEnvelope](s *Server, item store.RowBackup, write func(store.RowBackup, T) string) (string, error) {
	payload, err := openBackup[T](s, item)
	if err != nil {
		return "", err
	}
	return write(item, payload), nil
}

// restoreObjects puts a document engine's backup back with run, under the
// same policies as any other write to that object. label names what is
// restored in the activity log; run returns how many it put back, also when
// it stopped partway.
func (s *Server) restoreObjects(w http.ResponseWriter, r *http.Request, connection domain.Connection, kind sqlguard.Kind, database, object, label, statement string, run func(context.Context, engine.Connection) (int64, error)) {
	target, ctx, cancel, allowed := s.nosqlWriteGuard(w, r, connection, database, nosqlStatement(kind, database, object, true), statement)
	if !allowed {
		return
	}
	defer cancel()
	started := time.Now()
	restored, err := run(ctx, target)
	record := func(status string, meta auditMeta) {
		s.recordActivity(r, connection.ID, "-- Row backup restore: "+label+"\n"+statement, status, restored, elapsedMilliseconds(started), "", "", meta)
	}
	if err != nil {
		record("error", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	record("success", auditMeta{decision: "allow"})
	writeJSON(w, http.StatusOK, map[string]any{"rows": restored})
}

// statusRecorder remembers the status a handler wrote.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}
