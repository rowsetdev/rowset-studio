package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/policy"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// rowBackupLimit is the most rows an UPDATE or DELETE may change and still be
// backed up first.
const rowBackupLimit = 10_000

// rowBackupBytes is the most data those rows may hold. Ten thousand rows of a
// table with text, JSON or binary columns can be hundreds of megabytes, and a
// backup holds the rows, their encoded form, the JSON of that and the
// ciphertext at once, so the memory cost is several times the data. Past this
// much the backup is refused and the statement is left to the person to run
// without one, the same way too many rows is refused.
const rowBackupBytes = 64 << 20

// backupTarget is the single table and WHERE clause of a simple UPDATE or
// DELETE.
type backupTarget struct {
	kind, schema, table, where string
}

// backupTargetOf recognizes UPDATE t SET … WHERE … and DELETE FROM t WHERE …
// on one table. Statements that join, use other tables or a WITH clause are
// not backed up, because the rows they change cannot be selected reliably.
func backupTargetOf(info sqlguard.Info) (backupTarget, bool) {
	// A script is read as one statement carrying the riskiest kind and the
	// union of the flags, so its tokens no longer describe a single WHERE to
	// read the changed rows with. Rowset says a backup was skipped rather
	// than guess which statement's rows to save.
	if info.IsScript {
		return backupTarget{}, false
	}
	// A DELETE with no WHERE empties the table, which is exactly the write
	// worth saving: the default policy refuses it, so the only way it runs is
	// that someone deliberately allowed it. Every row is the row set here.
	wholeTable := info.Command == sqlguard.Delete && !info.HasWhere
	if (info.Command != sqlguard.Update && info.Command != sqlguard.Delete) || len(info.Tables) != 1 || (!info.HasWhere && !wholeTable) {
		return backupTarget{}, false
	}
	var top []sqlguard.Token
	for _, token := range info.Tokens {
		if token.Depth == 0 {
			top = append(top, token)
		}
	}
	if len(top) < 2 || top[0].Lower == "with" {
		return backupTarget{}, false
	}
	where, froms := -1, 0
	for index, token := range top {
		switch token.Lower {
		case "join", "using":
			return backupTarget{}, false
		case "from":
			froms++
		case "where":
			if where < 0 {
				where = index
			}
		}
	}
	if (where < 0 && !wholeTable) || (info.Command == sqlguard.Update && froms > 0) || (info.Command == sqlguard.Delete && (froms != 1 || top[1].Lower != "from")) {
		return backupTarget{}, false
	}
	table := info.Tables[0]
	if wholeTable {
		// DELETE … LIMIT 5 removes an arbitrary five rows, so the rows read
		// here would not be the rows deleted and putting them back would
		// collide with the ones that stayed. Those keep no backup.
		for _, token := range top[2:] {
			switch token.Lower {
			case "order", "limit", "returning", "option", "using", "where":
				return backupTarget{}, false
			}
		}
		return backupTarget{kind: "delete", schema: table.Schema, table: table.Name, where: "1=1"}, true
	}
	end := len(info.Raw)
	for _, token := range top[where+1:] {
		if token.Lower == "order" || token.Lower == "limit" || token.Lower == "returning" || token.Lower == "option" {
			end = token.Start
			break
		}
	}
	clause := strings.TrimRight(strings.TrimSpace(info.Raw[top[where].End:end]), "; \t\r\n")
	if clause == "" {
		return backupTarget{}, false
	}
	return backupTarget{kind: backupKind(info.Command), schema: table.Schema, table: table.Name, where: clause}, true
}

// numberToken reports whether an unquoted token is a number rather than a
// name: the lexer makes both identifiers.
func numberToken(token sqlguard.Token) bool {
	return !token.Quoted && token.Text != "" && token.Text[0] >= '0' && token.Text[0] <= '9'
}

// assignedColumns lists the columns an UPDATE writes, as the statement spells
// them, so only those need backing up. The second result is false when the
// SET list is not a plain column-by-column assignment - SET (a, b) = (SELECT
// ...) and the like - and the whole row is kept instead.
//
// backupTargetOf has already refused joins, extra FROM clauses and WITH, so
// the SET list here is the simple one every engine writes the same way.
func assignedColumns(info sqlguard.Info) (names, written []string, ok bool) {
	var top []sqlguard.Token
	for _, token := range info.Tokens {
		if token.Depth == 0 {
			top = append(top, token)
		}
	}
	start, end := -1, len(top)
	for index, token := range top {
		if token.Quoted {
			continue
		}
		if start < 0 && token.Lower == "set" {
			start = index + 1
			continue
		}
		if start >= 0 && token.Lower == "where" {
			end = index
			break
		}
	}
	if start < 0 || start >= end {
		return nil, nil, false
	}
	seen := map[string]bool{}
	for index := start; index < end; {
		// alias.column and schema.table.column: the column is the last name.
		// A number lexes as an identifier too, so SET 1 = 1 is refused here
		// rather than read as a column called 1.
		if !top[index].Identifier || numberToken(top[index]) {
			return nil, nil, false
		}
		name, raw := top[index].Lower, top[index].Text
		index++
		for index+1 < end && top[index].Text == "." && top[index+1].Identifier && !numberToken(top[index+1]) {
			name, raw = top[index+1].Lower, top[index+1].Text
			index += 2
		}
		if index >= end || top[index].Text != "=" {
			return nil, nil, false
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
			written = append(written, raw)
		}
		// The value runs to the next comma of the SET list.
		for index < end && top[index].Text != "," {
			index++
		}
		index++
	}
	if len(names) == 0 {
		return nil, nil, false
	}
	return names, written, true
}

func qualifiedTable(engineName, schema, table string) string {
	name := quoteSQLIdentifier(engineName, table)
	if schema != "" {
		name = quoteSQLIdentifier(engineName, schema) + "." + name
	}
	return name
}

// primaryKeySQL lists the primary-key columns of a table in key order.
func primaryKeySQL(engineName, schema, table string) string {
	switch strings.ToLower(engineName) {
	case "mysql", "mariadb":
		schemaSQL := "DATABASE()"
		if schema != "" {
			schemaSQL = importLiteral(engineName, schema)
		}
		return "SELECT column_name FROM information_schema.key_column_usage WHERE constraint_name = 'PRIMARY' AND table_schema = " + schemaSQL + " AND table_name = " + importLiteral(engineName, table) + " ORDER BY ordinal_position"
	case "sqlite":
		return "SELECT name FROM pragma_table_info(" + importLiteral(engineName, table) + ") WHERE pk > 0 ORDER BY pk"
	case "duckdb":
		return "SELECT unnest(constraint_column_names) FROM duckdb_constraints() WHERE constraint_type = 'PRIMARY KEY' AND table_name = " + importLiteral(engineName, table) + duckDBSchemaFilter(engineName, schema)
	case "mssql", "sqlserver":
		return "SELECT c.name FROM sys.indexes i JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id WHERE i.is_primary_key = 1 AND i.object_id = OBJECT_ID(" + importLiteral(engineName, qualifiedTable(engineName, schema, table)) + ") ORDER BY ic.key_ordinal"
	default:
		return "SELECT a.attname FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey) WHERE i.indisprimary AND i.indrelid = to_regclass(" + importLiteral(engineName, qualifiedTable(engineName, schema, table)) + ") ORDER BY array_position(i.indkey::int2[], a.attnum)"
	}
}

// cascadingTablesSQL lists the tables whose rows a DELETE on table also
// removes or rewrites through a foreign key's ON DELETE CASCADE, SET NULL or
// SET DEFAULT. Those rows are not in the backup. Empty where the engine has
// no such catalog.
func cascadingTablesSQL(engineName, schema, table string) string {
	switch strings.ToLower(engineName) {
	case "mysql", "mariadb":
		schemaSQL := "DATABASE()"
		if schema != "" {
			schemaSQL = importLiteral(engineName, schema)
		}
		return "SELECT DISTINCT table_name FROM information_schema.referential_constraints WHERE unique_constraint_schema = " + schemaSQL + " AND referenced_table_name = " + importLiteral(engineName, table) + " AND delete_rule IN ('CASCADE', 'SET NULL', 'SET DEFAULT')"
	case "sqlite":
		return "SELECT DISTINCT m.name FROM sqlite_master m, pragma_foreign_key_list(m.name) f WHERE m.type = 'table' AND f.\"table\" = " + importLiteral(engineName, table) + " COLLATE NOCASE AND f.on_delete IN ('CASCADE', 'SET NULL', 'SET DEFAULT')"
	case "mssql", "sqlserver":
		return "SELECT DISTINCT OBJECT_NAME(parent_object_id) FROM sys.foreign_keys WHERE referenced_object_id = OBJECT_ID(" + importLiteral(engineName, qualifiedTable(engineName, schema, table)) + ") AND delete_referential_action IN (1, 2, 3)"
	case "postgres", "postgresql", "cockroachdb":
		return "SELECT DISTINCT conrelid::regclass::text FROM pg_constraint WHERE contype = 'f' AND confrelid = to_regclass(" + importLiteral(engineName, qualifiedTable(engineName, schema, table)) + ") AND confdeltype IN ('c', 'n', 'd')"
	}
	return ""
}

// volatileWhere reports a WHERE that picks different rows each time it runs:
// a random function, or a subquery cut by LIMIT, TOP or a sample. Its backup
// would hold other rows than the ones the write changes.
func volatileWhere(engineName, where string) bool {
	tokens, err := sqlguard.LexDialect(sqlguard.DialectForEngine(engineName), where)
	if err != nil {
		return true
	}
	for index, token := range tokens {
		if token.Quoted {
			continue
		}
		switch token.Lower {
		case "random", "rand", "newid", "uuid", "gen_random_uuid", "random_uuid", "uuid_generate_v4", "uuidv4", "uuidv7", "crypt_gen_random", "clock_timestamp", "timeofday":
			if index+1 < len(tokens) && tokens[index+1].Text == "(" {
				return true
			}
		case "tablesample", "using_sample":
			return true
		case "limit", "top", "fetch", "offset":
			if token.Depth > 0 {
				return true
			}
		}
	}
	return false
}

// duckDBSchemaFilter narrows a DuckDB catalog query to a schema.
func duckDBSchemaFilter(engineName, schema string) string {
	if schema == "" {
		return ""
	}
	return " AND schema_name = " + importLiteral(engineName, schema)
}

// columnKindsSQL lists the columns a restore must treat specially: generated
// and computed columns (and SQL Server rowversion), which are never written,
// and identity columns, which need an override to take an explicit value.
func columnKindsSQL(engineName, schema, table string) string {
	switch strings.ToLower(engineName) {
	case "mysql", "mariadb":
		schemaSQL := "DATABASE()"
		if schema != "" {
			schemaSQL = importLiteral(engineName, schema)
		}
		// "refresh" is a column MySQL rewrites on its own with ON UPDATE
		// CURRENT_TIMESTAMP. The statement never names it, so a backup that
		// only keeps the written columns would lose its old value.
		return "SELECT column_name, CASE WHEN extra LIKE '%on update%' THEN 'refresh' ELSE 'generated' END FROM information_schema.columns WHERE table_schema = " + schemaSQL + " AND table_name = " + importLiteral(engineName, table) + " AND (extra IN ('STORED GENERATED', 'VIRTUAL GENERATED') OR extra LIKE '%on update%')"
	case "sqlite":
		return "SELECT name, 'generated' FROM pragma_table_xinfo(" + importLiteral(engineName, table) + ") WHERE hidden IN (2, 3)"
	case "duckdb":
		// DuckDB's catalog does not mark generated columns; they are virtual
		// and refuse writes, so a restore touching one fails visibly.
		return "SELECT NULL, NULL WHERE FALSE"
	case "mssql", "sqlserver":
		return "SELECT c.name, CASE WHEN c.is_computed = 1 OR t.name = 'timestamp' THEN 'generated' ELSE 'identity' END FROM sys.columns c JOIN sys.types t ON t.user_type_id = c.user_type_id WHERE c.object_id = OBJECT_ID(" + importLiteral(engineName, qualifiedTable(engineName, schema, table)) + ") AND (c.is_identity = 1 OR c.is_computed = 1 OR t.name = 'timestamp')"
	default:
		return "SELECT attname, CASE WHEN attgenerated <> '' THEN 'generated' WHEN attidentity = 'a' THEN 'identity_always' ELSE 'identity' END FROM pg_attribute WHERE attrelid = to_regclass(" + importLiteral(engineName, qualifiedTable(engineName, schema, table)) + ") AND attnum > 0 AND NOT attisdropped AND (attgenerated <> '' OR attidentity <> '')"
	}
}

// readRows runs a read on the pinned transaction or a pooled connection.
func (s *Server) readRows(ctx context.Context, target engine.Connection, transaction *engine.Transaction, query string, max int) ([]string, []string, [][]any, error) {
	columns, types, rows, _, err := s.readRowsWithin(ctx, target, transaction, query, max, 0)
	return columns, types, rows, err
}

// readRowsWithin reads at most max rows, and stops early when they hold more
// than maxBytes of data, reporting that as oversize. A maxBytes of zero reads
// up to max rows whatever they weigh. Stopping early is what keeps a backup of
// a table with large values from pulling the whole table into memory before
// anything has had the chance to refuse it.
func (s *Server) readRowsWithin(ctx context.Context, target engine.Connection, transaction *engine.Transaction, query string, max int, maxBytes int64) ([]string, []string, [][]any, bool, error) {
	var stream *engine.RowStream
	var err error
	if transaction != nil {
		stream, err = transaction.Query(ctx, query)
	} else {
		stream, err = s.engines.Query(ctx, target, query)
	}
	if err != nil {
		return nil, nil, nil, false, err
	}
	defer stream.Close()
	var rows [][]any
	var held int64
	for len(rows) < max {
		row, ok, err := stream.NextRaw()
		if err != nil {
			return nil, nil, nil, false, err
		}
		if !ok {
			break
		}
		rows = append(rows, row)
		if maxBytes > 0 {
			held += rowSize(row)
			if held > maxBytes {
				return stream.Columns(), stream.DatabaseTypes(), rows, true, nil
			}
		}
	}
	return stream.Columns(), stream.DatabaseTypes(), rows, false, nil
}

// rowSize is about how many bytes a row's values hold. It counts the text and
// binary values, which are the ones that grow without bound, and gives every
// other value a small fixed cost.
func rowSize(row []any) int64 {
	var size int64
	for _, value := range row {
		switch typed := value.(type) {
		case nil:
		case []byte:
			size += int64(len(typed))
		case string:
			size += int64(len(typed))
		default:
			size += 16
		}
	}
	return size
}

// backupValue keeps a value's kind so the restore script can write it back.
type backupValue struct {
	Kind  string `json:"t"`
	Value string `json:"v,omitempty"`
}

// isBinaryType reports whether a database type holds raw bytes, which are
// written back as hex even when they happen to be valid text.
func isBinaryType(databaseType string) bool {
	databaseType = strings.ToUpper(databaseType)
	for _, kind := range []string{"BINARY", "BYTEA", "BLOB", "IMAGE", "UNIQUEIDENTIFIER", "BIT", "GEOMETRY", "GEOGRAPHY", "HIERARCHYID"} {
		if strings.Contains(databaseType, kind) {
			return true
		}
	}
	return false
}

func encodeBackupValue(value any, databaseType string) backupValue {
	switch v := value.(type) {
	case nil:
		return backupValue{Kind: "null"}
	case bool:
		return backupValue{Kind: "bool", Value: strconv.FormatBool(v)}
	case int64:
		return backupValue{Kind: "num", Value: strconv.FormatInt(v, 10)}
	case int32:
		return backupValue{Kind: "num", Value: strconv.FormatInt(int64(v), 10)}
	case int:
		return backupValue{Kind: "num", Value: strconv.Itoa(v)}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return backupValue{Kind: "text", Value: specialFloatName(v)}
		}
		return backupValue{Kind: "num", Value: strconv.FormatFloat(v, 'g', -1, 64)}
	case float32:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return backupValue{Kind: "text", Value: specialFloatName(float64(v))}
		}
		return backupValue{Kind: "num", Value: strconv.FormatFloat(float64(v), 'g', -1, 32)}
	case time.Time:
		// Zone-aware types keep the offset; the others take the wall-clock
		// value, which every engine reads back into the same column type.
		if databaseType == "" {
			return backupValue{Kind: "time", Value: v.Format("2006-01-02 15:04:05.999999999")}
		}
		return backupValue{Kind: "time", Value: engine.FormatTime(v, databaseType)}
	case []byte:
		if !isBinaryType(databaseType) && utf8.Valid(v) {
			return backupValue{Kind: "text", Value: string(v)}
		}
		return backupValue{Kind: "bytes", Value: hex.EncodeToString(v)}
	case string:
		return backupValue{Kind: "text", Value: v}
	default:
		return backupValue{Kind: "text", Value: fmt.Sprint(v)}
	}
}

// specialFloatName is how PostgreSQL spells NaN and the infinities.
func specialFloatName(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	default:
		return "-Infinity"
	}
}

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

// rowBackupPayload is encrypted; the envelope binds it to its record.
type rowBackupPayload struct {
	BackupID  string          `json:"backupId"`
	UserID    string          `json:"userId"`
	Statement string          `json:"statement"`
	Columns   []string        `json:"columns"`
	Key       []string        `json:"key"`
	Rows      [][]backupValue `json:"rows"`
	// Generated columns are derived by the database and never written back.
	Generated []string `json:"generated,omitempty"`
	// Identity columns need OVERRIDING SYSTEM VALUE (PostgreSQL, when
	// IdentityAlways) or IDENTITY_INSERT (SQL Server) to take their old value.
	Identity       []string `json:"identity,omitempty"`
	IdentityAlways bool     `json:"identityAlways,omitempty"`
	// Types are the database types of Columns, as the driver names them.
	Types []string `json:"types,omitempty"`
}

// backupSelectList decides what the backup reads. A DELETE needs the whole
// row to put it back; an UPDATE only needs its key and the columns it writes,
// which keeps other people's later edits to the same row from being undone by
// a restore, and keeps values the statement never touched out of the backup.
// The whole row is read when the SET list cannot be read column by column,
// and when the statement writes a key column: the restore then has to find a
// row whose key has moved, and it says so rather than guessing.
func backupSelectList(engineName string, plan backupTarget, info sqlguard.Info, key, refreshed []string) string {
	if plan.kind != "update" {
		return "*"
	}
	names, written, ok := assignedColumns(info)
	if !ok {
		return "*"
	}
	inKey := map[string]bool{}
	for _, name := range key {
		inKey[strings.ToLower(name)] = true
	}
	list := make([]string, 0, len(key)+len(written)+len(refreshed))
	for _, name := range key {
		list = append(list, quoteSQLIdentifier(engineName, name))
	}
	for index, name := range names {
		if inKey[name] {
			return "*"
		}
		// The column as the statement wrote it: already quoted the way this
		// engine quotes, or unquoted and folded the way this engine folds.
		list = append(list, written[index])
	}
	taken := map[string]bool{}
	for _, name := range append(append([]string{}, key...), names...) {
		taken[strings.ToLower(name)] = true
	}
	for _, name := range refreshed {
		if !taken[strings.ToLower(name)] {
			list = append(list, quoteSQLIdentifier(engineName, name))
		}
	}
	return strings.Join(list, ", ")
}

// captureRowBackup saves the rows a simple UPDATE or DELETE is about to change
// and returns response fields describing the backup, or why none was taken.
// "backupBlocked" means the statement must not run until the user agrees to
// run it without a backup.
// Inside a PostgreSQL transaction the read runs under a savepoint, so a
// failed backup never aborts the caller's transaction.
func (s *Server) captureRowBackup(ctx context.Context, identity domain.Identity, connection domain.Connection, info sqlguard.Info, target engine.Connection, transaction *engine.Transaction, database string) Annotations {
	plan, ok := backupTargetOf(info)
	if s.vault == nil {
		return nil
	}
	if !ok {
		// Asked for and not taken: say so, or the person assumes there is one.
		if info.Command == sqlguard.Update || info.Command == sqlguard.Delete {
			return Annotations{"backupSkipped": "only an UPDATE or DELETE of one table with a plain WHERE is backed up; this one joins, reads another table, uses WITH or runs as part of a script"}
		}
		return nil
	}
	skipped := func(reason string) Annotations { return Annotations{"backupSkipped": reason} }
	blocked := func(reason string) Annotations { return Annotations{"backupBlocked": reason} }
	table := qualifiedTable(connection.Engine, plan.schema, plan.table)
	if volatileWhere(connection.Engine, plan.where) {
		return blocked("Its WHERE picks different rows each time it runs (a random function, or a subquery with LIMIT or TOP), so the backup would hold other rows than the ones changed. Make it pick the same rows every time, or run it without a backup.")
	}
	// CockroachDB speaks PostgreSQL's savepoints too, and without one a
	// failed backup read would leave the caller's transaction aborted.
	savepoint := transaction != nil && engine.PostgresFamily(connection.Engine)
	if savepoint {
		if _, err := transaction.Execute(ctx, "SAVEPOINT rowset_backup", 0); err != nil {
			return skipped("the transaction does not allow a backup")
		}
	}
	// The primary key and the column kinds decide what the backup must hold,
	// so they are read before the rows themselves.
	var keyRows, kindRows, rows [][]any
	var columns, types []string
	_, _, keyRows, readErr := s.readRows(ctx, target, transaction, primaryKeySQL(connection.Engine, plan.schema, plan.table), 64)
	if readErr == nil {
		_, _, kindRows, readErr = s.readRows(ctx, target, transaction, columnKindsSQL(connection.Engine, plan.schema, plan.table), 4096)
	}
	key := make([]string, 0, len(keyRows))
	for _, row := range keyRows {
		if len(row) > 0 {
			key = append(key, encodeBackupValue(row[0], "").Value)
		}
	}
	// Columns the engine rewrites on its own are part of the old row even
	// though the statement never names them.
	var refreshed []string
	for _, row := range kindRows {
		if len(row) >= 2 && encodeBackupValue(row[1], "").Value == "refresh" {
			refreshed = append(refreshed, encodeBackupValue(row[0], "").Value)
		}
	}
	var selectSQL string
	if readErr == nil {
		selectSQL = "SELECT " + backupSelectList(connection.Engine, plan, info, key, refreshed) + " FROM " + table + " WHERE " + plan.where
		if _, err := sqlguard.Parse(selectSQL); err != nil {
			readErr = errors.New("the changed rows could not be selected")
		}
	}
	oversize := false
	if readErr == nil {
		columns, types, rows, oversize, readErr = s.readRowsWithin(ctx, target, transaction, selectSQL, rowBackupLimit+1, rowBackupBytes)
	}
	// Rows in other tables that a DELETE takes with it through ON DELETE
	// CASCADE are not in this backup; the person is told which tables.
	var cascaded []string
	cascadeFailed := false
	if readErr == nil && plan.kind == "delete" && len(rows) > 0 {
		if query := cascadingTablesSQL(connection.Engine, plan.schema, plan.table); query != "" {
			_, _, cascades, err := s.readRows(ctx, target, transaction, query, 32)
			cascadeFailed = err != nil
			for _, row := range cascades {
				if len(row) > 0 {
					cascaded = append(cascaded, encodeBackupValue(row[0], "").Value)
				}
			}
		}
	}
	if savepoint {
		release := "RELEASE SAVEPOINT rowset_backup"
		if readErr != nil || cascadeFailed {
			release = "ROLLBACK TO SAVEPOINT rowset_backup"
		}
		_, _ = transaction.Execute(ctx, release, 0)
	}
	if readErr != nil {
		return skipped("the changed rows could not be read: " + readErr.Error())
	}
	if plan.kind == "update" && len(key) == 0 {
		return blocked(fmt.Sprintf("%s has no primary key, so the old values could not be put back.", plan.table))
	}
	if len(rows) == 0 {
		// Nothing to save, but the write is still checked against it: a
		// write that then changes rows changed ones the backup never saw.
		return Annotations{backupReadKey: int64(0)}
	}
	if len(rows) > rowBackupLimit {
		return blocked(fmt.Sprintf("This %s changes more than %d rows, too many to back up.", strings.ToUpper(plan.kind), rowBackupLimit))
	}
	if oversize {
		return blocked(fmt.Sprintf("The rows this %s changes hold more than %s, too much to back up.", strings.ToUpper(plan.kind), byteSize(rowBackupBytes)))
	}
	// Leading comments are left out of the saved statement.
	statement := info.Raw
	if len(info.Tokens) > 0 {
		statement = strings.TrimSpace(info.Raw[info.Tokens[0].Start:])
	}
	payload := rowBackupPayload{BackupID: id.New(), UserID: identity.UserID, Statement: statement, Columns: columns, Types: types, Key: key, Rows: make([][]backupValue, len(rows))}
	for _, row := range kindRows {
		if len(row) < 2 {
			continue
		}
		name, kind := encodeBackupValue(row[0], "").Value, encodeBackupValue(row[1], "").Value
		switch kind {
		case "generated":
			payload.Generated = append(payload.Generated, name)
		case "refresh":
			// Kept in the backup, but written back like any other column.
			continue
		case "identity_always":
			payload.IdentityAlways = true
			payload.Identity = append(payload.Identity, name)
		default:
			payload.Identity = append(payload.Identity, name)
		}
	}
	for index, row := range rows {
		payload.Rows[index] = make([]backupValue, len(row))
		for column, value := range row {
			databaseType := ""
			if column < len(types) {
				databaseType = types[column]
			}
			payload.Rows[index][column] = encodeBackupValue(value, databaseType)
		}
	}
	notes := s.storeRowBackup(identity, connection, payload, store.RowBackup{Database: database, Schema: plan.schema, Table: plan.table, Kind: plan.kind, Rows: int64(len(rows))})
	if len(cascaded) > 0 && notes["backup"] != nil {
		notes["backupWarning"] = "rows that foreign keys delete or change along with these, in " + strings.Join(cascaded, ", ") + ", are not in the backup"
	}
	return notes
}

// storeRowBackup encrypts a payload under its own id and keeps it. item says
// what was backed up; who, where and when are filled in here. A backup that
// cannot be stored is reported as skipped, never as taken.
func (s *Server) storeRowBackup(identity domain.Identity, connection domain.Connection, payload backupEnvelope, item store.RowBackup) Annotations {
	failed := Annotations{"backupSkipped": "the backup could not be stored"}
	plain, err := json.Marshal(payload)
	if err != nil {
		return failed
	}
	if item.Ciphertext, item.Nonce, err = s.vault.Encrypt(plain); err != nil {
		return failed
	}
	item.ID, item.UserID = payload.envelope()
	item.OrgID, item.ConnectionID = identity.OrgID, connection.ID
	item.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.store.CreateRowBackup(context.Background(), item); err != nil {
		return failed
	}
	return Annotations{"backup": map[string]any{"id": item.ID, "rows": item.Rows}}
}

// backupKind names a write the way row backups record it.
func backupKind(kind sqlguard.Kind) string {
	if kind == sqlguard.Delete {
		return "delete"
	}
	return "update"
}

// discardRowBackup removes the backup of a statement that failed, since it
// changed nothing.
func (s *Server) discardRowBackup(identity domain.Identity, annotations Annotations) {
	if backup, ok := annotations["backup"].(map[string]any); ok {
		if backupID, ok := backup["id"].(string); ok {
			_ = s.store.DeleteRowBackup(context.Background(), backupID, identity.UserID)
		}
	}
}

// backupEnvelope is what every backup payload carries whatever engine it
// came from: the record it belongs to and the person it belongs to. Decrypting
// one is the same work each time, so openBackup does it once for all of them.
type backupEnvelope interface {
	envelope() (backupID, userID string)
}

// openBackup decrypts a backup and checks it against its own record, so a
// payload cannot be read under another record's or another person's id.
func openBackup[T backupEnvelope](s *Server, item store.RowBackup) (T, error) {
	var payload T
	if s.vault == nil {
		return payload, errors.New("secret vault unavailable")
	}
	plain, err := s.vault.Decrypt(item.Ciphertext, item.Nonce)
	if err != nil {
		return payload, err
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		return payload, errors.New("the backup does not belong to this record")
	}
	if backupID, userID := payload.envelope(); backupID != item.ID || userID != item.UserID {
		return payload, errors.New("the backup does not belong to this record")
	}
	return payload, nil
}

func (p rowBackupPayload) envelope() (string, string) { return p.BackupID, p.UserID }

func (s *Server) openRowBackup(item store.RowBackup) (rowBackupPayload, error) {
	return openBackup[rowBackupPayload](s, item)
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

// reachableRowBackup reads a backup the caller may act on: their own, or,
// for an administrator, any backup in the organisation. An approved write is
// executed for its author, so without this the one person allowed to clear
// that write would be the one person unable to undo it.
func (s *Server) reachableRowBackup(ctx context.Context, identity domain.Identity, id string) (store.RowBackup, error) {
	if identity.IsAdmin() {
		return s.store.OrgRowBackup(ctx, id, identity.OrgID)
	}
	return s.store.RowBackup(ctx, id, identity.UserID)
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
	disabled, enabled, _, policyTimeout, err := s.resolvePolicies(r, identity, connection)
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
		decision := policy.Evaluate(policy.Input{Statement: info, Role: role.Name, ReadOnly: role.ReadOnly || connection.ReadOnly, Environment: connection.Environment, Disabled: disabled, Enabled: enabled})
		if !s.config.Shared || !identity.IsAdmin() {
			if decision, _, err = s.applyCustomPolicies(r, identity, connection, info, false, decision, 0); err != nil {
				writeError(w, http.StatusInternalServerError, "INTERNAL", "governance rules unavailable")
				return
			}
		}
		if decision.Effect != policy.Allow {
			normalized, hash := sqlguard.Normalize(info)
			s.recordActivity(r, connection.ID, statement, "blocked", 0, 0, normalized, hash, auditMeta{decision: "deny", reason: decision.Reason, policyID: decision.PolicyID})
			writePolicyError(w, http.StatusForbidden, "POLICY_DENIED", decision, nil)
			return
		}
	}
	primary := "primary"
	target, _, err := s.routedEngineConnection(r.Context(), identity, connection, item.Database, &primary, &first)
	if err != nil {
		writeError(w, http.StatusBadGateway, "EXEC_ERROR", err.Error())
		return
	}
	ctx, cancel := withConnectionTimeout(r, connection, policyTimeout, 10*time.Minute)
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

func (s *Server) listRowBackups(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	// An administrator sees the whole organisation's backups, since they are
	// the one who can put any of them back; everyone else sees their own.
	// This lists what was saved, not the values: those stay encrypted until
	// a restore or the admin-only script.
	items, err := s.store.ListRowBackups(r.Context(), identity.UserID)
	if identity.IsAdmin() {
		items, err = s.store.ListOrgRowBackups(r.Context(), identity.OrgID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "row backups unavailable")
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		statement := ""
		if payload, err := s.openRowBackup(item); err == nil {
			statement = payload.Statement
		}
		out = append(out, map[string]any{"id": item.ID, "userId": item.UserID, "connectionId": item.ConnectionID, "database": item.Database, "schema": item.Schema, "table": item.Table, "kind": item.Kind, "rows": item.Rows, "statement": statement, "createdAt": item.CreatedAt, "restoredAt": item.RestoredAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": out})
}

func (s *Server) rowBackupRestore(w http.ResponseWriter, r *http.Request) {
	// The script holds values as stored, before any result hook; on a shared
	// server only administrators may read it. Everyone can still restore.
	if identity := identityFromContext(r.Context()); s.config.Shared && !identity.IsAdmin() {
		writeError(w, http.StatusForbidden, "POLICY_DENIED", "only administrators can open a backup's script; use Restore instead")
		return
	}
	item, err := s.reachableRowBackup(r.Context(), identityFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "row backup not found")
		return
	}
	connection, err := s.store.Connection(r.Context(), item.ConnectionID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "the connection no longer exists")
		return
	}
	script, err := s.rowBackupScript(connection.Engine, item)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the backup could not be read")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sql": script, "connectionId": item.ConnectionID, "database": item.Database, "table": item.Table})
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

func (s *Server) deleteRowBackup(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteRowBackup(r.Context(), r.PathValue("id"), identityFromContext(r.Context()).UserID); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

// backupInTransaction reports the engines whose backed-up write runs in a
// transaction of Rowset's own together with the read that backs it up.
func backupInTransaction(engineName string) bool {
	switch strings.ToLower(engineName) {
	case "postgres", "postgresql", "cockroachdb", "mysql", "mariadb", "mssql", "sqlserver", "sqlite", "duckdb":
		return true
	}
	return false
}

// backupCountDiffers reports a write that changed another number of rows than
// its backup holds. MySQL and MariaDB count only the rows an UPDATE actually
// changed, so there an UPDATE may report fewer, never more.
func backupCountDiffers(engineName string, command sqlguard.Kind, backedUp any, affected int64) bool {
	rows, ok := backedUp.(int64)
	if !ok {
		return false
	}
	if command == sqlguard.Update && (strings.EqualFold(engineName, "mysql") || strings.EqualFold(engineName, "mariadb")) {
		return affected > rows
	}
	return affected != rows
}

// backupReadKey carries, between the backup and the write in one request, a
// backup that read no rows. It is removed before the response.
const backupReadKey = "backupRead"
