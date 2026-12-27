// Package sqlguard provides Rowset's dialect-aware SQL security analysis.
// It deliberately models only the structure needed for policy enforcement,
// statement rewriting, result-lineage fallback, and query fingerprinting.
package sqlguard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

type Kind string

// Dialect identifies the SQL surface accepted by the target engine. The
// security IR intentionally stays common; dialect-specific validation and
// rewriting can evolve behind this boundary without leaking vendor ASTs into
// Rowset Core.
type Dialect string

const (
	DialectGeneric  Dialect = "generic"
	DialectPostgres Dialect = "postgres"
	DialectMySQL    Dialect = "mysql"
	DialectMSSQL    Dialect = "mssql"
)

const (
	Select  Kind = "select"
	Insert  Kind = "insert"
	Update  Kind = "update"
	Delete  Kind = "delete"
	DDL     Kind = "ddl"
	Session Kind = "session"
	Other   Kind = "other"
	Unknown Kind = "unknown"
	Multi   Kind = "multi"
)

type TableRef struct {
	Schema string
	Name   string
	Alias  string
}

type Info struct {
	Dialect Dialect
	Kind    Kind
	// Command is the outer statement that determines whether the database
	// returns rows. Kind remains the highest-risk operation found anywhere in
	// a CTE, so a data-changing CTE cannot masquerade as a read.
	Command    Kind
	Tables     []TableRef
	HasWhere   bool
	IsDrop     bool
	IsTruncate bool
	// TouchesSession marks a statement that leaves state behind on the
	// connection it ran on - SET, DECLARE, a cursor, a temporary object - even
	// when it also changes rows. Such a statement needs a connection of its
	// own that is discarded afterwards, never a pooled one.
	TouchesSession bool
	// ControlsTransaction marks BEGIN/COMMIT/ROLLBACK and the rest of the
	// transaction verbs standing on their own. Rowset opens and ends
	// transactions itself, so these are refused rather than run.
	ControlsTransaction bool
	// SwitchesDatabase marks a bare USE: the connection a statement runs on is
	// chosen per request, so switching it inside one would be forgotten.
	SwitchesDatabase bool
	// LiftsReadOnly marks a setting that turns a session's or transaction's
	// read-only mode off: SET default_transaction_read_only = off, SET
	// TRANSACTION READ WRITE, PRAGMA query_only = 0. A read-only connection
	// relies on that mode, so the guardrail refuses these for it.
	LiftsReadOnly bool
	// IsScript marks several statements read as one: Kind is then the riskiest
	// of them, the flags are the union, and Tokens covers the whole script.
	// A caller that rewrites or reads back one statement needs to know it was
	// handed several.
	IsScript bool
	// Kinds preserves every classified operation in a script, so a custom
	// statement rule cannot miss a kind hidden by the script's riskiest one.
	Kinds []Kind
	// Unscoped names every kind a script performs without a WHERE. A script
	// is judged by one kind, so "UPDATE a SET x=1 WHERE id=1; DELETE FROM b"
	// would otherwise report a WHERE for the update and hide that the delete
	// empties a table. Nil for a single statement, where Kind and HasWhere
	// already say it.
	Unscoped []Kind
	Raw      string
	Tokens   []Token
}

// LacksWhere reports whether the statement performs kind without a WHERE,
// whether it is one statement or one of several in a script.
func (i Info) LacksWhere(kind Kind) bool {
	if i.Kind == kind && !i.HasWhere {
		return true
	}
	for _, unscoped := range i.Unscoped {
		if unscoped == kind {
			return true
		}
	}
	return false
}

type Token struct {
	Text       string
	Lower      string
	Start, End int
	Depth      int
	Identifier bool
	// Quoted marks a quoted identifier ("where", `where`, [where]): its Lower
	// is the bare name, so it must never be read as a keyword.
	Quoted bool
}

// keyword reports whether the token is the unquoted keyword word.
func (t Token) keyword(word string) bool { return !t.Quoted && t.Lower == word }

// reservedWord reports whether the token is an unquoted clause keyword.
func (t Token) reservedWord() bool { return !t.Quoted && reserved[t.Lower] }

func Parse(sql string) (Info, error) {
	return ParseDialect(DialectGeneric, sql)
}

const (
	parseCacheShards     = 16
	parseCacheShardLimit = 512
	maxCachedSQLBytes    = 16 << 10
)

type parseCacheKey struct {
	dialect Dialect
	sql     string
}

type parseCacheShard struct {
	mu      sync.RWMutex
	entries map[parseCacheKey]Info
	order   []parseCacheKey
	next    int
}

var parseCache [parseCacheShards]parseCacheShard

// ParseDialect returns Rowset's compact security IR for one statement. It is
// deliberately not a general-purpose vendor AST. Successful parses are kept
// in a bounded, sharded cache; Info and its Tokens must be treated as immutable.
func ParseDialect(dialect Dialect, sql string) (Info, error) {
	if !dialect.Valid() {
		return Info{Dialect: dialect, Kind: Unknown, Raw: sql}, fmt.Errorf("unsupported SQL dialect %q", dialect)
	}
	key := parseCacheKey{dialect: dialect, sql: sql}
	if len(sql) <= maxCachedSQLBytes {
		shard := &parseCache[parseCacheIndex(key)]
		shard.mu.RLock()
		info, ok := shard.entries[key]
		shard.mu.RUnlock()
		if ok {
			return info, nil
		}
	}
	info, err := parseDialect(dialect, sql)
	if err == nil && len(sql) <= maxCachedSQLBytes {
		cacheParsed(key, info)
	}
	return info, err
}

// scriptRank orders kinds by how much a statement can do, so a script is
// judged by the riskiest thing in it. Unrecognised SQL outranks even DDL: a
// script Rowset cannot read in full is judged as one it cannot read, rather
// than by the statements it happened to understand.
var scriptRank = map[Kind]int{
	Session: 0, Select: 1, Insert: 2, Update: 2, Delete: 2, DDL: 3, Other: 4, Unknown: 5,
}

// mergeScript reads a script of several statements as one Info. Refusing every
// script outright also refused every maintenance script - the batched delete,
// the reindex, the SET-and-loop - so each statement is read instead and the
// script carries the riskiest kind with the union of the flags. A DROP buried
// in a script therefore still trips the DROP rule, and a DELETE without WHERE
// still trips that one, which a blanket refusal never had to get right.
func mergeScript(dialect Dialect, sql string, statements []string) Info {
	merged := Info{Dialect: dialect, Kind: Session, Command: Session, Raw: sql, IsScript: true}
	parts := make([]Info, 0, len(statements))
	for _, statement := range statements {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		part, err := classifyStatement(dialect, statement)
		if err != nil {
			// One statement Rowset cannot read makes the whole script
			// unreadable; the guardrail decides what to do with that.
			part.Kind, part.Command = Unknown, Unknown
		}
		parts = append(parts, part)
		for _, kind := range append([]Kind{part.Kind}, part.Kinds...) {
			found := false
			for _, existing := range merged.Kinds {
				found = found || existing == kind
			}
			if !found {
				merged.Kinds = append(merged.Kinds, kind)
			}
		}
		if scriptRank[part.Kind] > scriptRank[merged.Kind] {
			merged.Kind, merged.Command = part.Kind, part.Kind
		}
		merged.IsDrop = merged.IsDrop || part.IsDrop
		merged.IsTruncate = merged.IsTruncate || part.IsTruncate
		merged.TouchesSession = merged.TouchesSession || part.TouchesSession
		merged.ControlsTransaction = merged.ControlsTransaction || part.ControlsTransaction
		merged.SwitchesDatabase = merged.SwitchesDatabase || part.SwitchesDatabase
		merged.LiftsReadOnly = merged.LiftsReadOnly || part.LiftsReadOnly

	}
	if len(parts) == 0 {
		merged.Kind, merged.Command = Unknown, Unknown
		return merged
	}
	// The script's own tokens, not the statements' concatenated: a caller that
	// reads a statement back out of Raw by token position - the row backup
	// here, statement rewriting in a plugin - would otherwise slice the wrong
	// text, silently. Lexing the whole script keeps every position pointing
	// where it says it does, and gives Normalize something to fingerprint.
	if tokens, err := LexDialect(dialect, sql); err == nil {
		merged.Tokens = tokens
	}
	// A WHERE only counts when every statement of the deciding kind has one:
	// "DELETE FROM a; DELETE FROM b WHERE id = 1" must still trip the rule
	// against a DELETE without WHERE.
	merged.HasWhere = true
	deciding := 0
	for _, part := range parts {
		if part.Kind != merged.Kind {
			continue
		}
		deciding++
		if !part.HasWhere {
			merged.HasWhere = false
		}
	}
	if deciding == 0 {
		merged.HasWhere = false
	}
	// Only one kind decides the script, and update, insert and delete are
	// equally risky, so the deciding kind can hide another one: the delete of
	// "UPDATE a SET x=1 WHERE id=1; DELETE FROM b" is as unscoped as it would
	// be on its own. Each statement's own missing WHERE is recorded so the
	// guardrails judge all of them, not only the one the script is named by.
	for _, part := range parts {
		merged.Unscoped = append(merged.Unscoped, part.Unscoped...)
	}
	for _, part := range parts {
		if part.HasWhere || merged.LacksWhere(part.Kind) {
			continue
		}
		switch part.Kind {
		// An INSERT takes no WHERE, so there is nothing unscoped about it.
		case Update, Delete:
		case Select:
			// A SELECT with no table - "SELECT 1", a function call - has no
			// row set to scope.
			if len(part.Tables) == 0 {
				continue
			}
		default:
			continue
		}
		merged.Unscoped = append(merged.Unscoped, part.Kind)
	}
	seen := map[TableRef]bool{}
	for _, part := range parts {
		for _, table := range part.Tables {
			if seen[table] {
				continue
			}
			seen[table] = true
			merged.Tables = append(merged.Tables, table)
		}
	}
	return merged
}

func parseDialect(dialect Dialect, sql string) (Info, error) {
	statements, err := splitStatements(dialect, sql)
	if err != nil {
		return Info{Dialect: dialect, Kind: Unknown, Raw: sql}, err
	}
	if len(statements) == 0 {
		return Info{Dialect: dialect, Kind: Unknown, Raw: sql}, fmt.Errorf("empty SQL")
	}
	if len(statements) != 1 {
		return mergeScript(dialect, sql, statements), nil
	}
	return classifyStatement(dialect, statements[0])
}

// classifyStatement reads one statement. parseDialect has already split the
// text, so whatever arrives here is a single statement.
func classifyStatement(dialect Dialect, statement string) (Info, error) {
	raw := strings.TrimSpace(statement)
	tokens, err := LexDialect(dialect, raw)
	if err != nil || len(tokens) == 0 {
		return Info{Dialect: dialect, Kind: Unknown, Raw: raw}, fmt.Errorf("unclassifiable SQL: %w", err)
	}
	info := Info{Dialect: dialect, Raw: raw, Tokens: tokens}
	first := tokens[0].Lower
	switch first {
	case "select", "values", "table", "show", "describe", "desc", "fetch":
		// FETCH reads the next rows of an open cursor, so it is a read like
		// any other: row limits and masking apply to what it returns.
		info.Kind = Select
	case "from", "summarize", "pivot", "pivot_wider", "unpivot", "pivot_longer":
		// DuckDB reads with FROM t, SUMMARIZE t and PIVOT t, and ClickHouse
		// takes FROM t SELECT too. Elsewhere none of these opens a statement.
		info.Kind = Other
		if dialect == DialectGeneric && !tokens[0].Quoted {
			info.Kind = Select
			classifyReadPrefix(&info)
		}
	case "pragma":
		info.Kind = pragmaKind(tokens)
	case "explain":
		// PostgreSQL's EXPLAIN ANALYZE runs the statement it explains, so
		// EXPLAIN ANALYZE DELETE really deletes. Plain EXPLAIN only plans.
		info.Kind = Select
		if explainRuns(tokens) {
			classifyBlock(&info)
		}
	case "with":
		info.Kind, info.Command = classifyWith(tokens)
	case "insert", "replace", "upsert":
		info.Kind = Insert
	case "update", "merge":
		info.Kind = Update
		if updatesStatistics(dialect, tokens) {
			// SQL Server's UPDATE STATISTICS rebuilds optimizer statistics,
			// like ANALYZE: maintenance DDL, not a row update without WHERE.
			info.Kind, info.Command = DDL, DDL
		}
	case "delete":
		info.Kind = Delete
	case "drop":
		info.Kind, info.IsDrop = DDL, true
	case "truncate":
		info.Kind, info.IsTruncate = DDL, true
	case "begin", "if", "while", "else":
		// These can wrap other statements (BEGIN TRY … END TRY, IF EXISTS(…)
		// DELETE …), so the block takes the kind of the riskiest statement
		// inside it. A block that wraps nothing - BEGIN TRANSACTION, IF with
		// only an assignment - stays session control.
		classifyBlock(&info)
	case "set":
		// SET GLOBAL and SET PERSIST change the server for everyone - one of
		// them turns the audit log off - so they are administration, not
		// session state.
		info.Kind = Session
		if next := nextLower(tokens, 0); next == "global" || next == "persist" || next == "persist_only" {
			info.Kind = DDL
		}
	case "use", "start", "commit", "rollback", "savepoint", "release", "discard",
		// Local to the session and changing no data: a variable, table
		// variable or cursor declaration, a message, the rest of the cursor
		// verbs, control flow that wraps nothing, and the batch separator.
		// Scripts that gather diagnostics start with these.
		// WAITFOR stays unclassified on purpose: it holds a session open and
		// is the classic timing probe, so the guardrail should see it.
		"declare", "print", "open", "close", "deallocate", "throw", "raiserror",
		"return", "break", "continue", "goto", "go", "listen", "unlisten", "notify":
		info.Kind = Session
	case "create", "alter", "rename", "comment", "grant", "revoke", "call", "copy", "execute", "exec", "vacuum", "analyze", "attach", "detach",
		"do", "load", "bulk", "optimize", "system", "kill", "put", "get", "remove", "undrop", "refresh", "reindex", "cluster", "dbcc",
		// Server and storage administration: it changes the installation
		// even when it changes no row, so it is never a read.
		"backup", "restore", "checkpoint", "shutdown", "reconfigure", "flush", "reset", "lock", "unlock", "repair", "install", "uninstall":
		info.Kind = DDL
	default:
		// Includes PREPARE: its statement is a string this parser cannot see
		// through, so it stays unclassified and the guardrail decides.
		info.Kind = Other
	}
	// T-SQL needs no semicolon between statements: "SELECT 1 DELETE FROM t"
	// and "DECLARE @n int DELETE FROM t" are two statements the server runs
	// one after the other. A read or session statement that goes on into a
	// write is judged by that write.
	if dialect == DialectMSSQL && (info.Kind == Select || info.Kind == Session) && info.Command != DDL {
		before := info.Kind
		classifyImplicitStatements(&info)
		if scriptRank[info.Kind] < scriptRank[before] {
			info.Kind, info.Command = before, before
		}
	}
	// ALTER ... DROP removes schema objects just as DROP does. Ignore quoted
	// identifiers, comments and string literals when marking the operation.
	if tokens[0].keyword("alter") {
		for _, token := range tokens[1:] {
			if token.Depth == 0 && token.keyword("drop") {
				info.IsDrop = true
				break
			}
		}
	}
	if info.Command == "" {
		info.Command = info.Kind
	}
	for _, token := range tokens {
		if token.Depth == 0 && token.keyword("where") {
			info.HasWhere = true
			break
		}
	}
	if info.Kind == Update || info.Kind == Delete {
		info.HasWhere = writesHaveEffectiveWhere(tokens)
	} else if info.HasWhere && info.Kind == Select && whereIsTautology(tokens) {
		info.HasWhere = false
	}
	if dialect == DialectGeneric && tokens[0].keyword("alter") {
		info.Unscoped = unscopedMutations(tokens)
	}
	markSessionEffects(&info)
	info.Tables = extractTables(tokens)
	if writesOnlyToATableVariable(info) {
		info.Kind = Session
	}
	if selectCreatesSomething(info) || selectCallsAdminFunction(info) {
		info.Kind, info.Command = DDL, DDL
	}
	return info, nil
}

// adminFunctions change the server rather than return rows: they end other
// sessions, reload or rewrite the configuration, move the WAL, manage
// replication slots, reset a sequence, or read and write server files.
var adminFunctions = map[string]bool{
	"pg_terminate_backend": true, "pg_cancel_backend": true, "pg_reload_conf": true, "pg_rotate_logfile": true,
	"pg_switch_wal": true, "pg_switch_xlog": true, "pg_create_restore_point": true, "pg_promote": true,
	"pg_wal_replay_pause": true, "pg_wal_replay_resume": true, "pg_start_backup": true, "pg_stop_backup": true,
	"pg_backup_start": true, "pg_backup_stop": true, "pg_create_physical_replication_slot": true,
	"pg_create_logical_replication_slot": true, "pg_drop_replication_slot": true, "pg_replication_origin_drop": true,
	"set_config": true, "setval": true, "lo_import": true, "lo_export": true, "lo_unlink": true,
	"pg_file_write": true, "pg_file_unlink": true, "pg_file_rename": true,
	// Reading the server's own files is administration too, even on a
	// connection whose user is allowed to.
	"pg_read_file": true, "pg_read_binary_file": true, "pg_ls_dir": true,
	// dblink runs any statement it is given, DELETE ... RETURNING included.
	"dblink": true, "dblink_exec": true, "dblink_send_query": true,
	// SQL Server's pass-through rowsets run their query text on another
	// server, so SELECT * FROM OPENQUERY(srv, 'DELETE ...') deletes there.
	"openquery": true, "openrowset": true, "opendatasource": true,
	"load_extension": true,
}

// selectCallsAdminFunction reports a SELECT (or WITH ... SELECT) that calls
// one of adminFunctions: SELECT pg_terminate_backend(pid) FROM
// pg_stat_activity ends every session it reads, so it cannot pass as a read.
// Only a name followed by "(" counts; a column of that name is still a read.
func selectCallsAdminFunction(info Info) bool {
	if info.Kind != Select {
		return false
	}
	for index, token := range info.Tokens {
		if index+1 < len(info.Tokens) && info.Tokens[index+1].Text == "(" && adminFunctions[token.Lower] {
			return true
		}
	}
	return false
}

// selectCreatesSomething reports a SELECT that writes instead of returning
// rows: SELECT ... INTO new_table creates a table on SQL Server and
// PostgreSQL, and SELECT ... INTO OUTFILE/DUMPFILE writes a file on MySQL.
// SELECT ... INTO @variable only fills session state and stays a read.
func selectCreatesSomething(info Info) bool {
	if info.Kind != Select {
		return false
	}
	for index, token := range info.Tokens {
		if !token.keyword("into") || token.Depth != 0 || index+1 >= len(info.Tokens) {
			continue
		}
		// DuckDB's UNPIVOT t ON a, b INTO NAME n VALUE v names result columns.
		if info.Tokens[0].keyword("unpivot") && info.Tokens[index+1].keyword("name") {
			continue
		}
		return !strings.HasPrefix(info.Tokens[index+1].Text, "@")
	}
	return false
}

// writesOnlyToATableVariable reports a write whose target is a T-SQL table
// variable and which reads no table: it changes nothing in the database, so
// it is session state like any other local variable. A write that reads a
// table (INSERT INTO @rows SELECT ... FROM customers) keeps its kind, so
// masking and row filters still apply to what it reads.
func writesOnlyToATableVariable(info Info) bool {
	if len(info.Tables) > 0 || (info.Kind != Insert && info.Kind != Update && info.Kind != Delete) {
		return false
	}
	target := ""
	for index, token := range info.Tokens {
		if index+1 >= len(info.Tokens) {
			break
		}
		if token.Lower == "into" || token.Lower == "update" || (token.Lower == "from" && info.Kind == Delete) {
			target = info.Tokens[index+1].Text
			break
		}
	}
	return strings.HasPrefix(target, "@")
}

func parseCacheIndex(key parseCacheKey) uint32 {
	// FNV-1a without an allocation for dialect + SQL concatenation.
	hash := uint32(2166136261)
	for index := 0; index < len(key.dialect); index++ {
		hash = (hash ^ uint32(key.dialect[index])) * 16777619
	}
	for index := 0; index < len(key.sql); index++ {
		hash = (hash ^ uint32(key.sql[index])) * 16777619
	}
	return hash & (parseCacheShards - 1)
}

func cacheParsed(key parseCacheKey, info Info) {
	shard := &parseCache[parseCacheIndex(key)]
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if shard.entries == nil {
		shard.entries = make(map[parseCacheKey]Info, parseCacheShardLimit)
	}
	if _, exists := shard.entries[key]; exists {
		return
	}
	if len(shard.order) < parseCacheShardLimit {
		shard.order = append(shard.order, key)
	} else {
		delete(shard.entries, shard.order[shard.next])
		shard.order[shard.next] = key
		shard.next = (shard.next + 1) % parseCacheShardLimit
	}
	shard.entries[key] = info
}

// DialectForEngine maps a connection engine to the dialect whose lexing
// rules it follows. MariaDB shares MySQL's rules, including "#" comments.
func DialectForEngine(engine string) Dialect {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "postgres", "postgresql", "cockroach", "cockroachdb":
		return DialectPostgres
	case "mysql", "mariadb":
		return DialectMySQL
	case "mssql", "sqlserver":
		return DialectMSSQL
	default:
		return DialectGeneric
	}
}

// hashStartsComment reports whether "#" begins a line comment in dialect. It
// does on MySQL and MariaDB; on PostgreSQL "#" is an operator and on SQL
// Server it belongs to temporary-table names, so treating it as a comment
// there would hide a trailing ";" and the statement after it. Generic keeps
// the historical behaviour for callers with no known engine.
func hashStartsComment(dialect Dialect) bool {
	return dialect == DialectMySQL || dialect == DialectGeneric
}

func (dialect Dialect) Valid() bool {
	switch dialect {
	case DialectGeneric, DialectPostgres, DialectMySQL, DialectMSSQL:
		return true
	default:
		return false
	}
}

func whereIsTautology(tokens []Token) bool {
	start := -1
	var expression []Token
	for index, token := range tokens {
		if token.keyword("where") && token.Depth == 0 && start < 0 {
			start = index + 1
			continue
		}
		if start >= 0 && token.Depth == 0 && token.reservedWord() && token.Lower != "where" {
			break
		}
		if start >= 0 && index >= start {
			expression = append(expression, token)
		}
	}
	return expressionIsTautology(expression)
}

// expressionIsTautology reports a WHERE expression that holds on every row:
// one constantBoolean can prove true, or one where some OR branch reads no
// column at all ("WHERE 'a' LIKE '%'", "WHERE NULL IS NULL", "WHERE id > 0
// OR 1"). A branch with no column has the same value on every row, so it
// either keeps every row or none; only one proven false (WHERE 1 = 0, the
// usual way to copy a table's shape) is left alone.
func expressionIsTautology(expression []Token) bool {
	known, value := constantBoolean(expression)
	if known {
		return value
	}
	for _, branch := range topLevelBranches(expression, "or") {
		if len(branch) == 0 || referencesColumn(branch) {
			continue
		}
		if known, value := constantBoolean(branch); !known || value {
			return true
		}
	}
	return false
}

// topLevelBranches splits tokens at the operator where it is not nested in
// parentheses, after unwrapping parentheses around the whole expression.
func topLevelBranches(tokens []Token, operator string) [][]Token {
	for wrapsAll(tokens) {
		tokens = tokens[1 : len(tokens)-1]
	}
	if len(tokens) == 0 {
		return nil
	}
	depth := tokens[0].Depth
	var branches [][]Token
	start := 0
	for index, token := range tokens {
		if token.Depth == depth && token.keyword(operator) {
			branches = append(branches, tokens[start:index])
			start = index + 1
		}
	}
	return append(branches, tokens[start:])
}

// valueWords are the words of an expression that are not names: operators,
// literals and the niladic functions that take no parentheses.
var valueWords = map[string]bool{
	"and": true, "or": true, "not": true, "is": true, "null": true, "true": true, "false": true, "unknown": true,
	"like": true, "ilike": true, "glob": true, "regexp": true, "rlike": true, "similar": true, "to": true, "escape": true,
	"between": true, "in": true, "exists": true, "case": true, "when": true, "then": true, "else": true, "end": true,
	"distinct": true, "from": true, "any": true, "some": true, "all": true, "collate": true, "binary": true, "div": true, "mod": true,
	"select": true, "as": true, "interval": true, "date": true, "time": true, "timestamp": true,
	"current_date": true, "current_time": true, "current_timestamp": true, "localtime": true, "localtimestamp": true,
	"current_user": true, "session_user": true, "user": true, "current_role": true,
}

// referencesColumn reports whether an expression names anything that could
// be a column: an identifier that is not a function call, a keyword or a
// literal. A T-SQL @variable or a bind parameter is a value, not a column.
func referencesColumn(tokens []Token) bool {
	for index, token := range tokens {
		if token.Quoted {
			return true
		}
		if !token.Identifier || valueWords[token.Lower] || literalToken(token.Text) || strings.HasPrefix(token.Text, "@") {
			continue
		}
		if index+1 < len(tokens) && tokens[index+1].Text == "(" {
			continue
		}
		return true
	}
	return false
}

func constantBoolean(tokens []Token) (bool, bool) {
	for wrapsAll(tokens) {
		tokens = tokens[1 : len(tokens)-1]
	}
	if len(tokens) == 0 {
		return false, false
	}
	depth := tokens[0].Depth
	for _, operator := range []string{"or", "and"} {
		found, allKnown, result := false, true, operator == "and"
		start := 0
		for index := 0; index <= len(tokens); index++ {
			if index < len(tokens) && (tokens[index].Depth != depth || !tokens[index].keyword(operator)) {
				continue
			}
			if index == len(tokens) && !found {
				break
			}
			found = true
			known, value := constantBoolean(tokens[start:index])
			if !known {
				allKnown = false
			} else if operator == "or" && value {
				return true, true
			} else if operator == "and" && !value {
				return true, false
			}
			result = result && value || operator == "or" && (result || value)
			start = index + 1
		}
		if found && allKnown {
			return true, result
		}
		if found {
			return false, false
		}
	}
	if len(tokens) == 1 && !tokens[0].Quoted {
		switch tokens[0].Lower {
		case "true":
			return true, true
		case "false":
			return true, false
		}
	}
	if len(tokens) >= 2 && tokens[0].keyword("not") {
		known, value := constantBoolean(tokens[1:])
		return known, !value
	}
	if len(tokens) == 3 {
		left, right, operator := tokens[0].Text, tokens[2].Text, tokens[1].Text
		switch operator {
		case "=":
			// Equal only when it holds on every row: the same column on both
			// sides, or two literals. A column against a literal is unknown.
			if strings.EqualFold(left, right) {
				return true, true
			}
			if literalToken(left) && literalToken(right) {
				return true, false
			}
			return false, false
		case "!", "<": // lexer splits != and <> into two tokens; handled below.
		}
		leftNumber, leftErr := strconv.ParseFloat(left, 64)
		rightNumber, rightErr := strconv.ParseFloat(right, 64)
		if leftErr == nil && rightErr == nil {
			switch operator {
			case ">":
				return true, leftNumber > rightNumber
			case "<":
				return true, leftNumber < rightNumber
			}
		}
	}
	// The lexer splits two-character operators into two tokens.
	if len(tokens) == 4 {
		left, right, operator := tokens[0].Text, tokens[3].Text, tokens[1].Text+tokens[2].Text
		switch operator {
		case "!=", "<>":
			// A column differs from a literal only on some rows.
			if strings.EqualFold(left, right) {
				return true, false
			}
			if literalToken(left) && literalToken(right) {
				return true, true
			}
		case "<=", ">=":
			leftNumber, leftErr := strconv.ParseFloat(left, 64)
			rightNumber, rightErr := strconv.ParseFloat(right, 64)
			if leftErr == nil && rightErr == nil {
				return true, operator == "<=" && leftNumber <= rightNumber || operator == ">=" && leftNumber >= rightNumber
			}
		}
	}
	return false, false
}

func literalToken(text string) bool {
	if _, err := strconv.ParseFloat(text, 64); err == nil {
		return true
	}
	return strings.HasPrefix(text, "'") || strings.HasPrefix(strings.ToUpper(text), "N'")
}

func wrapsAll(tokens []Token) bool {
	if len(tokens) < 2 || tokens[0].Text != "(" || tokens[len(tokens)-1].Text != ")" || tokens[0].Depth != tokens[len(tokens)-1].Depth {
		return false
	}
	base := tokens[0].Depth
	for _, token := range tokens[1 : len(tokens)-1] {
		if token.Depth <= base {
			return false
		}
	}
	return true
}

// classifyReadPrefix judges a statement that opens like a read by any write it
// goes on into. A name behind a dot and a function call (replace(name, …)) are
// not statements.
func classifyReadPrefix(info *Info) {
	for index, token := range info.Tokens {
		if index == 0 || token.Quoted || info.Tokens[index-1].Text == "." || nextLower(info.Tokens, index) == "(" {
			continue
		}
		if implicitStatementVerbs[token.Lower] {
			classifyBlock(info)
			return
		}
	}
}

// readsNamedTable reports SUMMARIZE t and PIVOT t, DuckDB's reads that name
// their table without FROM, on their own or inside a subquery.
func readsNamedTable(tokens []Token, index int) bool {
	if tokens[index].Quoted || index+1 >= len(tokens) {
		return false
	}
	switch tokens[index].Lower {
	case "summarize", "pivot", "pivot_wider", "unpivot", "pivot_longer":
	default:
		return false
	}
	if index > 0 {
		switch tokens[index-1].Lower {
		case "(", "as", ";", "explain", "analyze":
		default:
			return false
		}
	}
	next := tokens[index+1]
	return next.Quoted || !reserved[next.Lower] && next.Lower != "select"
}

func classifyWith(tokens []Token) (Kind, Kind) {
	// Command is the first top-level operation after the CTE declarations.
	// Kind is promoted when a nested CTE itself changes data. UPDATE in a
	// SELECT ... FOR UPDATE clause is not a data-changing command token.
	command, risk := Select, Select
	for index, token := range tokens[1:] {
		actual := index + 1
		if actual > 0 && tokens[actual-1].Lower == "for" {
			continue
		}
		kind, operation := tokenKind(token.Lower)
		if !operation {
			continue
		}
		if token.Depth == 0 {
			command = kind
		}
		if kind == Insert || kind == Update || kind == Delete {
			risk = kind
		}
	}
	if risk == Select {
		risk = command
	}
	return risk, command
}

// explainRuns reports whether an EXPLAIN executes the statement it explains,
// which it does once ANALYZE is asked for.
func explainRuns(tokens []Token) bool {
	for _, token := range tokens[1:] {
		if token.keyword("analyze") || token.keyword("analyse") {
			return true
		}
	}
	return false
}

// sessionStateVerbs name the statements whose whole effect is state left
// behind on the connection: a setting, a variable, a cursor, a message, a
// pause. They count only as a statement's own opening verb - SET also opens
// the assignment list of every UPDATE, which leaves nothing behind.
var sessionStateVerbs = map[string]bool{
	"set": true, "declare": true, "open": true, "close": true, "deallocate": true,
	"fetch": true, "print": true, "raiserror": true, "throw": true, "waitfor": true,
	"listen": true, "unlisten": true, "prepare": true, "discard": true, "reset": true,
}

// sessionLockFunctions take a lock held by the session until it is released
// or the connection closes: PostgreSQL's advisory locks, MySQL's named locks.
var sessionLockFunctions = map[string]bool{
	"pg_advisory_lock": true, "pg_advisory_lock_shared": true, "pg_try_advisory_lock": true,
	"pg_try_advisory_lock_shared": true, "get_lock": true,
}

// transactionVerbs name the statements that end a transaction or mark a point
// inside one.
var transactionVerbs = map[string]bool{
	"commit": true, "rollback": true, "savepoint": true, "release": true,
}

// markSessionEffects records what a statement needs from the connection it
// runs on, which is a separate question from how risky it is: a maintenance
// script can both change rows and leave a variable behind, so these are flags
// rather than a kind.
func markSessionEffects(info *Info) {
	if len(info.Tokens) == 0 {
		return
	}
	first := info.Tokens[0]
	if first.Quoted {
		return
	}
	switch {
	case transactionVerbs[first.Lower]:
		info.ControlsTransaction = true
	case first.Lower == "start" || first.Lower == "begin":
		// START TRANSACTION and BEGIN TRANSACTION, and a bare BEGIN, which
		// opens a transaction on PostgreSQL and MySQL. BEGIN TRY and a
		// BEGIN … END block wrap statements of their own and are not control.
		switch next := nextLower(info.Tokens, 0); next {
		case "transaction", "tran", "work", "":
			info.ControlsTransaction = true
		case "isolation", "deferrable", "read", "not":
			// BEGIN ISOLATION LEVEL …, BEGIN READ WRITE: still a transaction.
			info.ControlsTransaction = true
		}
	case first.Lower == "use":
		info.SwitchesDatabase = true
	}
	info.LiftsReadOnly = liftsReadOnly(info.Tokens)
	if sessionStateVerbs[first.Lower] || first.Lower == "pragma" && info.Kind != Select {
		info.TouchesSession = true
		return
	}
	for index, token := range info.Tokens {
		if token.Quoted {
			continue
		}
		// A session-level lock outlives the statement on the connection that
		// took it; on a pooled connection it would stay held, and the unlock
		// could land on another connection and do nothing.
		if sessionLockFunctions[token.Lower] && index+1 < len(info.Tokens) && info.Tokens[index+1].Text == "(" {
			info.TouchesSession = true
			return
		}
		// A temporary table outlives the statement that created it exactly as
		// a variable does, so it needs the same connection of its own. On SQL
		// Server its name carries the # itself; elsewhere the keyword says so.
		if strings.HasPrefix(token.Lower, "#") {
			info.TouchesSession = true
			return
		}
		if (token.Lower == "temporary" || token.Lower == "temp") && index > 0 {
			switch info.Tokens[0].Lower {
			case "create", "drop", "declare":
				info.TouchesSession = true
				return
			}
		}
	}
}

// classifyBlock gives a T-SQL block or control-flow statement the kind of the
// riskiest statement it contains. Statement splitting cuts on semicolons, so
// "BEGIN TRY DELETE FROM orders" can arrive as one statement; without this it
// would pass as session control and skip every write rule.
func classifyBlock(info *Info) {
	info.Kind, info.Command = Session, Session
	rank := map[Kind]int{Session: 0, Select: 1, Insert: 2, Update: 2, Delete: 2, DDL: 3}
	for _, token := range info.Tokens[1:] {
		kind, operation := tokenKind(token.Lower)
		if !operation {
			switch token.Lower {
			case "drop":
				kind, operation = DDL, true
				info.IsDrop = true
			case "truncate":
				kind, operation = DDL, true
				info.IsTruncate = true
			case "create", "alter", "grant", "revoke", "exec", "execute", "call", "backup", "restore", "rename":
				kind, operation = DDL, true
			}
		}
		if operation && rank[kind] > rank[info.Kind] {
			info.Kind, info.Command = kind, kind
		}
	}
}

// updatesStatistics is SQL Server's UPDATE STATISTICS table. An UPDATE of a
// table named statistics has a SET clause, so it stays an update.
func updatesStatistics(dialect Dialect, tokens []Token) bool {
	if dialect != DialectMSSQL && dialect != DialectGeneric || len(tokens) < 3 || tokens[0].Lower != "update" || tokens[1].Lower != "statistics" {
		return false
	}
	for _, token := range tokens[2:] {
		if token.keyword("set") {
			return false
		}
	}
	return true
}

func tokenKind(value string) (Kind, bool) {
	switch value {
	case "select", "values", "table":
		return Select, true
	case "insert", "replace", "upsert":
		return Insert, true
	case "update", "merge":
		return Update, true
	case "delete":
		return Delete, true
	}
	return Other, false
}

func writesHaveEffectiveWhere(tokens []Token) bool {
	found := false
	for index, token := range tokens {
		if !token.keyword("update") && !token.keyword("merge") && !token.keyword("delete") || index > 0 && tokens[index-1].keyword("for") {
			continue
		}
		found = true
		where := -1
		for next := index + 1; next < len(tokens); next++ {
			candidate := tokens[next]
			if candidate.Depth < token.Depth {
				break
			}
			if candidate.Depth == token.Depth && candidate.keyword("where") {
				where = next
				break
			}
		}
		if where < 0 || whereAtDepthIsTautology(tokens[where+1:], token.Depth) {
			return false
		}
	}
	return found
}

func whereAtDepthIsTautology(tokens []Token, depth int) bool {
	expression := make([]Token, 0, len(tokens))
	for _, token := range tokens {
		if token.Depth < depth || token.Depth == depth && token.reservedWord() {
			break
		}
		expression = append(expression, token)
	}
	return expressionIsTautology(expression)
}

func Normalize(info Info) (string, string) {
	parts := make([]string, 0, len(info.Tokens))
	for _, token := range info.Tokens {
		parts = append(parts, token.Lower)
	}
	normalized := strings.Join(parts, " ")
	sum := sha256.Sum256([]byte(normalized))
	return normalized, hex.EncodeToString(sum[:])
}

func ExactHash(sql string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sql)))
	return hex.EncodeToString(sum[:])
}

func IsWrite(kind Kind) bool {
	return kind == Insert || kind == Update || kind == Delete || kind == DDL
}

func SecondarySafe(info Info) bool {
	if info.Kind != Select {
		return false
	}
	dangerous := map[string]bool{"into": true, "insert": true, "update": true, "delete": true, "merge": true, "lock": true, "nextval": true, "setval": true, "pg_advisory_lock": true, "get_lock": true, "release_lock": true, "openrowset": true, "opendatasource": true}
	for index, token := range info.Tokens {
		if dangerous[token.Lower] {
			return false
		}
		if token.Lower == "for" && index+1 < len(info.Tokens) && (info.Tokens[index+1].Lower == "update" || info.Tokens[index+1].Lower == "share") {
			return false
		}
	}
	return true
}

func splitStatements(dialect Dialect, sql string) ([]string, error) {
	tokens, err := LexDialect(dialect, sql)
	if err != nil {
		return nil, err
	}
	var result []string
	start := 0
	// A procedure, function, trigger or event definition keeps the
	// semicolons of its body: BEGIN and CASE open a block and END closes it,
	// while END IF, END LOOP and the like close their own statements and
	// BEGIN TRAN opens no block.
	routine, depth, first := false, 0, true
	// seen marks a token since the last separator: a part with none holds
	// only comments or whitespace (a trailing "-- note" after the last
	// statement) and is not a statement to classify.
	seen := false
	for index, token := range tokens {
		if token.Text != ";" || token.Depth != 0 {
			seen = true
		}
		if first {
			routine, first = routineDefinition(tokens[index:]), false
		}
		if routine && token.Depth == 0 {
			switch token.Lower {
			case "case":
				depth++
			case "begin":
				if next := nextLower(tokens, index); next != "tran" && next != "transaction" && next != "distributed" && next != "work" {
					depth++
				}
			case "end":
				if next := nextLower(tokens, index); depth > 0 && next != "if" && next != "loop" && next != "while" && next != "repeat" {
					depth--
				}
			}
		}
		if token.Text == ";" && token.Depth == 0 && (!routine || depth == 0) {
			if part := strings.TrimSpace(sql[start:token.Start]); part != "" && seen {
				result = append(result, part)
			}
			start = token.End
			first, depth, seen = true, 0, false
		}
	}
	if part := strings.TrimSpace(sql[start:]); part != "" && seen {
		result = append(result, part)
	}
	return result, nil
}

func nextLower(tokens []Token, index int) string {
	if index+1 < len(tokens) {
		return tokens[index+1].Lower
	}
	return ""
}

// routineDefinition reports whether tokens start CREATE [OR REPLACE | OR
// ALTER] [DEFINER = ...] PROCEDURE, FUNCTION, TRIGGER or EVENT.
func routineDefinition(tokens []Token) bool {
	if len(tokens) == 0 || tokens[0].Lower != "create" {
		return false
	}
	for _, token := range tokens[1:min(len(tokens), 16)] {
		if token.Depth != 0 {
			return false
		}
		switch token.Lower {
		case "procedure", "proc", "function", "trigger", "event":
			return true
		case "table", "view", "index", "unique", "schema", "database", "sequence", "type", "user", "role", "materialized", "temporary", "temp", "extension", "as", "select":
			return false
		}
	}
	return false
}

// LexDialect tokenizes sql using dialect's comment rules.
func LexDialect(dialect Dialect, sql string) ([]Token, error) {
	return lexDialect(dialect, sql, false)
}

// LexForCompletion tokenizes an editor draft that may have open parentheses.
// Execution and policy checks use LexDialect, which requires balanced input.
func LexForCompletion(dialect Dialect, sql string) ([]Token, error) {
	return lexDialect(dialect, sql, true)
}

func lexDialect(dialect Dialect, sql string, allowOpenParentheses bool) ([]Token, error) {
	var out []Token
	depth, executable := 0, 0
	for i := 0; i < len(sql); {
		if unicode.IsSpace(rune(sql[i])) {
			i++
			continue
		}
		if i+1 < len(sql) && sql[i:i+2] == "--" {
			i += 2
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			continue
		}
		if sql[i] == '#' && hashStartsComment(dialect) {
			i++
			for i < len(sql) && sql[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < len(sql) && sql[i:i+2] == "/*" {
			// MySQL runs what is inside /*! ... */ and /*!50100 ... */, so
			// that text is SQL, not a comment: skip only the marker and keep
			// lexing. Everything else in it is then seen by the rules.
			if marker := executableCommentMarker(dialect, sql[i:]); marker > 0 {
				i += marker
				executable++
				continue
			}
			commentDepth := 1
			i += 2
			for i < len(sql) && commentDepth > 0 {
				// Only PostgreSQL and SQL Server nest block comments; on
				// MySQL the first */ ends the comment and what follows is
				// live SQL again.
				if i+1 < len(sql) && sql[i:i+2] == "/*" && nestsComments(dialect) {
					commentDepth++
					i += 2
				} else if i+1 < len(sql) && sql[i:i+2] == "*/" {
					commentDepth--
					i += 2
				} else {
					i++
				}
			}
			if commentDepth != 0 {
				return nil, fmt.Errorf("unterminated comment")
			}
			continue
		}
		// The end of an executable comment closes nothing in the statement.
		if executable > 0 && i+1 < len(sql) && sql[i:i+2] == "*/" {
			executable--
			i += 2
			continue
		}
		start := i
		if sql[i] == '$' {
			if delimiter, ok := dollarQuoteDelimiter(sql[i:]); ok {
				closing := strings.Index(sql[i+len(delimiter):], delimiter)
				if closing < 0 {
					return nil, fmt.Errorf("unterminated dollar-quoted string")
				}
				i += len(delimiter) + closing + len(delimiter)
				out = append(out, Token{Text: sql[start:i], Lower: "?", Start: start, End: i, Depth: depth})
				continue
			}
		}
		if sql[i] == '\'' {
			i++
			for i < len(sql) {
				// MySQL escapes with a backslash unless NO_BACKSLASH_ESCAPES
				// is set, so '\'' is one string and not the start of another.
				if sql[i] == '\\' && backslashEscapes(dialect) && i+1 < len(sql) {
					i += 2
					continue
				}
				if sql[i] == '\'' {
					if i+1 < len(sql) && sql[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			if i > len(sql) || sql[i-1] != '\'' {
				return nil, fmt.Errorf("unterminated string")
			}
			out = append(out, Token{Text: sql[start:i], Lower: "?", Start: start, End: i, Depth: depth})
			continue
		}
		if sql[i] == '"' || sql[i] == '`' || sql[i] == '[' {
			open := sql[i]
			close := open
			if open == '[' {
				close = ']'
			}
			i++
			for i < len(sql) {
				if sql[i] == close {
					if i+1 < len(sql) && sql[i+1] == close {
						i += 2
						continue
					}
					break
				}
				i++
			}
			if i >= len(sql) {
				return nil, fmt.Errorf("unterminated quoted identifier")
			}
			i++
			text := sql[start:i]
			out = append(out, Token{Text: text, Lower: strings.ToLower(strings.Trim(text, "\"`[]")), Start: start, End: i, Depth: depth, Identifier: true, Quoted: true})
			continue
		}
		if isIdent(sql[i]) {
			i++
			for i < len(sql) && isIdent(sql[i]) {
				i++
			}
			text := sql[start:i]
			out = append(out, Token{Text: text, Lower: strings.ToLower(text), Start: start, End: i, Depth: depth, Identifier: true})
			continue
		}
		switch sql[i] {
		case '(':
			out = append(out, Token{Text: "(", Lower: "(", Start: i, End: i + 1, Depth: depth})
			depth++
		case ')':
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("unbalanced parenthesis")
			}
			out = append(out, Token{Text: ")", Lower: ")", Start: i, End: i + 1, Depth: depth})
		default:
			out = append(out, Token{Text: sql[i : i+1], Lower: strings.ToLower(sql[i : i+1]), Start: i, End: i + 1, Depth: depth})
		}
		i++
	}
	if depth != 0 && !allowOpenParentheses {
		return nil, fmt.Errorf("unbalanced parenthesis")
	}
	return out, nil
}

// executableCommentMarker returns the length of a MySQL executable comment
// marker at the start of sql ("/*!" or "/*!50100"), or 0 when there is none.
func executableCommentMarker(dialect Dialect, sql string) int {
	if dialect != DialectMySQL && dialect != DialectGeneric {
		return 0
	}
	if !strings.HasPrefix(sql, "/*!") {
		return 0
	}
	length := 3
	for length < len(sql) && sql[length] >= '0' && sql[length] <= '9' {
		length++
	}
	return length
}

// nestsComments reports whether /* */ nests. PostgreSQL and SQL Server nest
// them; MySQL does not.
func nestsComments(dialect Dialect) bool {
	return dialect != DialectMySQL
}

// backslashEscapes reports whether a backslash escapes the next character
// inside a string literal, as it does on MySQL by default.
func backslashEscapes(dialect Dialect) bool {
	return dialect == DialectMySQL
}

func dollarQuoteDelimiter(sql string) (string, bool) {
	if len(sql) < 2 || sql[0] != '$' {
		return "", false
	}
	for index := 1; index < len(sql); index++ {
		if sql[index] == '$' {
			return sql[:index+1], true
		}
		if !(sql[index] == '_' || sql[index] >= 'a' && sql[index] <= 'z' || sql[index] >= 'A' && sql[index] <= 'Z' || index > 1 && sql[index] >= '0' && sql[index] <= '9') {
			return "", false
		}
	}
	return "", false
}

// isIdent also accepts every non-ASCII byte, so an identifier written in
// Turkish, Greek or Japanese stays one token. Splitting it would leave a
// table called "m" for musteri and masking or row filters keyed by the real
// name would never match it.
func isIdent(ch byte) bool {
	return ch == '_' || ch == '$' || ch >= 0x80 || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
}

// fromClauseEnds are the words that end a FROM clause at its own depth; a
// comma after one of them no longer separates tables.
var fromClauseEnds = map[string]bool{
	"select": true, "where": true, "prewhere": true, "group": true, "order": true, "limit": true, "offset": true, "fetch": true,
	"union": true, "intersect": true, "except": true, "set": true, "values": true, "returning": true, "having": true,
	"window": true, "qualify": true, "into": true, "for": true, "duplicate": true, "conflict": true, "option": true,
	"settings": true, "format": true, "when": true, "connect": true, "start": true, "cluster": true, "distribute": true, "sort": true,
}

// subqueryStarts are the words that make a parenthesis in a FROM clause a
// query of its own, whose tables are found by its own FROM.
var subqueryStarts = map[string]bool{
	"select": true, "with": true, "values": true, "from": true, "table": true, "insert": true, "update": true, "delete": true,
	"summarize": true, "pivot": true, "pivot_wider": true, "unpivot": true, "pivot_longer": true, "describe": true, "show": true,
}

// writeModifiers stand between a write's verb and its table.
var writeModifiers = map[string]bool{"low_priority": true, "high_priority": true, "delayed": true, "quick": true, "ignore": true}

func extractTables(tokens []Token) []TableRef {
	var tables []TableRef
	seen := map[string]bool{}
	add := func(ref TableRef) {
		key := ref.Schema + "." + ref.Name + "." + ref.Alias
		if !seen[key] {
			seen[key] = true
			tables = append(tables, ref)
		}
	}
	for i := 0; i < len(tokens); i++ {
		keyword, previous := tokens[i].Lower, ""
		if i > 0 {
			previous = tokens[i-1].Lower
		}
		list := false
		switch keyword {
		case "from":
			// IS DISTINCT FROM compares two values.
			if insideFromTakingFunction(tokens, i) || previous == "distinct" {
				continue
			}
			list = true
		case "using":
			// DELETE FROM a USING b and MERGE INTO a USING b read b. JOIN b
			// USING (id) names columns, and Cassandra's USING TIMESTAMP 100 and
			// USING TTL 60 set a value.
			if first := tokens[0].Lower; first != "delete" && first != "merge" && first != "with" {
				continue
			}
			if next := nextLower(tokens, i); next == "(" && !usingOpensQuery(tokens, i) || next == "timestamp" || next == "ttl" {
				continue
			}
			list = true
		case "update":
			// ON DUPLICATE KEY UPDATE assigns columns of the row being
			// inserted; it names no second table.
			if i > 0 && tokens[i-1].keyword("key") {
				continue
			}
			list = true
		case "into":
			// INTO OUTFILE and INTO DUMPFILE name a file, not a table.
			if i+1 < len(tokens) && (tokens[i+1].keyword("outfile") || tokens[i+1].keyword("dumpfile")) {
				continue
			}
		case "join", "straight_join", "truncate":
		case "table":
			// PostgreSQL's TABLE t is SELECT * FROM t, alone or as a subquery.
			switch previous {
			case "", "(", "union", "all", "except", "intersect":
			default:
				continue
			}
		case "insert", "replace", "delete":
			// INTO and FROM are optional on MySQL and SQL Server.
			next := i + 1
			for next < len(tokens) && writeModifiers[tokens[next].Lower] {
				next++
			}
			if i > 0 && previous != ";" && previous != "begin" || next >= len(tokens) || tokens[next].reservedWord() || tokens[next].Text == "(" {
				continue
			}
		default:
			if !readsNamedTable(tokens, i) {
				continue
			}
		}
		collectTables(tokens, i+1, list, add)
	}
	return tables
}

// usingOpensQuery reports USING ( SELECT …: a source query, not a column list.
func usingOpensQuery(tokens []Token, at int) bool {
	return at+2 < len(tokens) && !tokens[at+2].Quoted && subqueryStarts[tokens[at+2].Lower]
}

// collectTables adds the table named at tokens[at] and, for a list, the ones
// after each comma up to the end of the clause: FROM a, b reads b as well.
// Parentheses that only group tables, FROM (a JOIN b), are looked into. JOIN
// names its table itself, so joined tables are left to extractTables.
func collectTables(tokens []Token, at int, list bool, add func(TableRef)) {
	if at >= len(tokens) {
		return
	}
	depth := tokens[at].Depth
	for j := at; ; j++ {
		for j < len(tokens) && !tokens[j].Quoted && (tokens[j].Lower == "table" || writeModifiers[tokens[j].Lower]) && j+1 < len(tokens) && tokens[j+1].Identifier {
			j++
		}
		// ONLY t and LATERAL f() put a word before the name. A table called
		// "only" would be followed by a clause, a comma or nothing.
		if j+1 < len(tokens) && (tokens[j].keyword("only") || tokens[j].keyword("lateral")) && (tokens[j+1].Text == "(" || tokens[j+1].Identifier && !tokens[j+1].reservedWord() && tokens[j+1].Lower != "as") {
			j++
		}
		// UPDATE TOP (5) t
		if j+1 < len(tokens) && tokens[j].keyword("top") && tokens[j+1].Text == "(" {
			for j += 2; j < len(tokens) && tokens[j].Depth > depth; j++ {
			}
			j++
		}
		if j >= len(tokens) {
			return
		}
		if tokens[j].Text == "(" {
			if j+1 < len(tokens) && (tokens[j+1].Quoted || !subqueryStarts[tokens[j+1].Lower]) {
				collectTables(tokens, j+1, true, add)
			}
		} else if tokens[j].Identifier {
			j = addTable(tokens, j, add)
		}
		if !list {
			return
		}
		for j < len(tokens) && (tokens[j].Text != "," || tokens[j].Depth != depth) {
			if tokens[j].Depth < depth || tokens[j].Depth == depth && (tokens[j].Text == ";" || !tokens[j].Quoted && fromClauseEnds[tokens[j].Lower]) {
				return
			}
			j++
		}
		if j >= len(tokens) {
			return
		}
	}
}

// addTable reads schema.name [AS] alias at tokens[at] and returns the index
// of the last token it is sure about.
func addTable(tokens []Token, at int, add func(TableRef)) int {
	parts := []string{tokens[at].Lower}
	j := at + 1
	for j+1 < len(tokens) && tokens[j].Text == "." && tokens[j+1].Identifier {
		parts = append(parts, tokens[j+1].Lower)
		j += 2
	}
	last := j - 1
	ref := TableRef{Name: parts[len(parts)-1]}
	if len(parts) > 1 {
		ref.Schema = parts[len(parts)-2]
	}
	if j < len(tokens) && tokens[j].Lower == "as" {
		j++
	}
	if j < len(tokens) && tokens[j].Identifier && !reserved[tokens[j].Lower] && !tokens[j].keyword("select") {
		ref.Alias = tokens[j].Lower
	}
	add(ref)
	return last + 1
}

var reserved = map[string]bool{"from": true, "into": true, "outfile": true, "dumpfile": true, "where": true, "join": true, "straight_join": true, "left": true, "right": true, "full": true, "inner": true, "outer": true, "cross": true, "on": true, "group": true, "order": true, "limit": true, "offset": true, "fetch": true, "returning": true, "union": true, "intersect": true, "except": true, "set": true, "values": true, "using": true, "with": true, "use": true, "force": true, "ignore": true, "window": true, "qualify": true, "for": true, "having": true}

// readPragmas are the SQLite and DuckDB pragmas that take an argument and
// still only read: PRAGMA table_info(orders) describes a table.
var readPragmas = map[string]bool{
	"table_info": true, "table_xinfo": true, "table_list": true, "index_list": true, "index_info": true,
	"index_xinfo": true, "foreign_key_list": true, "foreign_key_check": true, "integrity_check": true,
	"quick_check": true, "storage_info": true, "show": true, "database_size": true, "metadata_info": true,
	"function_list": true, "pragma_list": true, "module_list": true, "collation_list": true,
	"database_list": true, "compile_options": true,
}

// writePragmas change the database file even with no argument.
var writePragmas = map[string]bool{
	"optimize": true, "wal_checkpoint": true, "incremental_vacuum": true, "force_checkpoint": true,
}

// pragmaKind tells a PRAGMA that reads from one that writes. PRAGMA
// user_version = 7 rewrites the file header, PRAGMA journal_mode = OFF turns
// off crash safety and PRAGMA writable_schema = 1 unlocks the schema, so a
// PRAGMA that sets something is administration, not a read. DuckDB's bare
// enable_/disable_ pragmas change only the session.
func pragmaKind(tokens []Token) Kind {
	name := 1
	if len(tokens) > 3 && tokens[2].Text == "." {
		name = 3
	}
	if name >= len(tokens) {
		return Select
	}
	pragma := tokens[name].Lower
	for _, token := range tokens[name+1:] {
		if token.Depth == 0 && token.Text == "=" {
			return DDL
		}
	}
	if name+1 < len(tokens) && tokens[name+1].Text == "(" && !readPragmas[pragma] {
		return DDL
	}
	if writePragmas[pragma] {
		return DDL
	}
	if strings.HasPrefix(pragma, "enable_") || strings.HasPrefix(pragma, "disable_") {
		return Session
	}
	return Select
}

// implicitStatementVerbs start a T-SQL statement wherever they stand at the
// top level of a batch; none of them can be a column or clause keyword of a
// SELECT or DECLARE, so their presence means a second statement.
var implicitStatementVerbs = map[string]bool{
	"insert": true, "update": true, "delete": true, "merge": true, "drop": true, "truncate": true,
	"create": true, "alter": true, "grant": true, "revoke": true, "deny": true, "exec": true, "execute": true,
	"backup": true, "restore": true, "dbcc": true, "kill": true, "shutdown": true, "bulk": true, "reconfigure": true,
}

// classifyImplicitStatements upgrades a T-SQL read or session statement that
// carries a second, unterminated statement: "SELECT 1 DELETE FROM t".
func classifyImplicitStatements(info *Info) {
	found := false
	for index, token := range info.Tokens[1:] {
		actual := index + 1
		if token.Quoted || token.Depth != 0 || !implicitStatementVerbs[token.Lower] {
			continue
		}
		// DECLARE c CURSOR FOR SELECT ... FOR UPDATE names updatable columns.
		if token.Lower == "update" && info.Tokens[actual-1].keyword("for") {
			continue
		}
		found = true
		break
	}
	if !found {
		return
	}
	classifyBlock(info)
	if info.Kind == Session {
		info.Kind, info.Command = DDL, DDL
	}
}

// readOnlySettings are the settings that hold a session or transaction
// read-only on PostgreSQL, CockroachDB, MySQL, MariaDB and SQLite.
var readOnlySettings = map[string]bool{
	"default_transaction_read_only": true, "transaction_read_only": true, "tx_read_only": true,
	"query_only": true, "read_only": true, "super_read_only": true,
}

// liftsReadOnly reports a statement that sets one of readOnlySettings or asks
// for a READ WRITE transaction mode.
func liftsReadOnly(tokens []Token) bool {
	if len(tokens) == 0 || tokens[0].Quoted {
		return false
	}
	switch tokens[0].Lower {
	case "set", "pragma", "reset", "begin", "start", "alter":
	default:
		return false
	}
	for index, token := range tokens {
		if token.Quoted {
			continue
		}
		if readOnlySettings[strings.TrimPrefix(token.Lower, "@@")] {
			return true
		}
		if token.Lower == "read" && index+1 < len(tokens) && tokens[index+1].keyword("write") {
			return true
		}
	}
	return false
}

// fromTakingFunctions use FROM inside their parentheses for an argument:
// EXTRACT(YEAR FROM created_at), SUBSTRING(name FROM 2), TRIM(BOTH FROM x).
var fromTakingFunctions = map[string]bool{"extract": true, "substring": true, "substr": true, "trim": true, "overlay": true, "position": true}

// insideFromTakingFunction reports a FROM that is one of those arguments.
func insideFromTakingFunction(tokens []Token, at int) bool {
	depth := tokens[at].Depth
	if depth == 0 {
		return false
	}
	for index := at - 1; index > 0; index-- {
		if tokens[index].Text == "(" && tokens[index].Depth == depth-1 {
			return fromTakingFunctions[tokens[index-1].Lower] && !tokens[index-1].Quoted
		}
	}
	return false
}

// unscopedMutations finds ClickHouse mutations that change every row: ALTER
// TABLE t DELETE WHERE 1 and ALTER TABLE t UPDATE a = 1 WHERE 1 = 1. They are
// written as ALTER, so the kind alone would hide them from the rules against
// a DELETE or UPDATE without WHERE.
func unscopedMutations(tokens []Token) []Kind {
	var unscoped []Kind
	for index, token := range tokens {
		if token.Quoted || token.Depth != 0 || index+2 >= len(tokens) {
			continue
		}
		kind := Kind("")
		switch {
		case token.Lower == "delete" && (tokens[index+1].keyword("where") || tokens[index+1].keyword("in")):
			kind = Delete
		case token.Lower == "update" && tokens[index+2].Text == "=":
			kind = Update
		default:
			continue
		}
		scoped := false
		for next := index + 1; next < len(tokens); next++ {
			if tokens[next].Depth == 0 && tokens[next].keyword("where") {
				scoped = !whereAtDepthIsTautology(tokens[next+1:], 0)
				break
			}
		}
		if !scoped {
			unscoped = append(unscoped, kind)
		}
	}
	return unscoped
}
