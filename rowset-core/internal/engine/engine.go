package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	mysqlclient "github.com/go-mysql-org/go-mysql/client"
	gosqlmysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
	"golang.org/x/crypto/ssh"
)

type Connection struct {
	ID                           string
	Engine, Host                 string
	Port                         int
	Database, Username, Password string
	TLS                          TLSSettings
	PoolSize                     int
	// SSH, when enabled, is an SSH server the database is reached through.
	SSH                  SSHConfig
	ContactPoints        []string
	CassandraConsistency string
	CassandraPageSize    int
	// ReadOnly opens the pool in the database's own read-only mode where the
	// engine has one (PostgreSQL, CockroachDB, MySQL, MariaDB, SQLite), so a
	// function or procedure that writes fails there too, not only the
	// statements the guardrail can read.
	ReadOnly bool
}
type Result struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowsAffected int64    `json:"rowsAffected,omitempty"`
	DurationMS   int64    `json:"durationMs"`
	Truncated    bool     `json:"truncated,omitempty"`
}

type RowStream struct {
	rows    *sql.Rows
	columns []string
	types   []string
	origins []domain.ColumnOrigin
	started time.Time
	release func() error
	closed  sync.Once
	// pointers are the scan targets, kept between rows so a large result
	// allocates one slice per row instead of two.
	pointers []any
}

func (s *RowStream) Columns() []string       { return append([]string(nil), s.columns...) }
func (s *RowStream) DatabaseTypes() []string { return append([]string(nil), s.types...) }
func (s *RowStream) ColumnOrigins() []domain.ColumnOrigin {
	return append([]domain.ColumnOrigin(nil), s.origins...)
}
func (s *RowStream) DurationMS() int64 { return time.Since(s.started).Milliseconds() }
func (s *RowStream) Close() (result error) {
	s.closed.Do(func() {
		result = s.rows.Close()
		if s.release != nil {
			result = errors.Join(result, s.release())
		}
	})
	return result
}
func (s *RowStream) Next() ([]any, bool, error) {
	values, ok, err := s.NextRaw()
	if ok {
		normalizeValues(values, s.types)
	}
	return values, ok, err
}

// NextRaw returns the next row as the driver scanned it, with binary values
// still as bytes.
func (s *RowStream) NextRaw() ([]any, bool, error) {
	if !s.rows.Next() {
		return nil, false, s.rows.Err()
	}
	values := make([]any, len(s.columns))
	// The scan targets are reused across rows; only the values they point at
	// are new, because the caller keeps those.
	if len(s.pointers) != len(values) {
		s.pointers = make([]any, len(values))
	}
	for index := range values {
		s.pointers[index] = &values[index]
	}
	if err := s.rows.Scan(s.pointers...); err != nil {
		return nil, false, err
	}
	return values, true, nil
}

// NextResultSet moves to the next result a batch produced. One statement
// returns one result; a batch of several SELECTs returns one each, and a
// client that stopped at the first would show only part of what it ran.
// Column names, types and origins are re-read for the new result; origins are
// dropped, because they are resolved from the statement the stream was opened
// with and no longer describe what is being read.
func (s *RowStream) NextResultSet() (bool, error) {
	if !s.rows.NextResultSet() {
		return false, s.rows.Err()
	}
	columns, err := s.rows.Columns()
	if err != nil {
		return false, err
	}
	// A statement that changed rows instead of returning them has no columns
	// of its own; it is not a result to show, so skip past it.
	if len(columns) == 0 {
		return s.NextResultSet()
	}
	types := make([]string, len(columns))
	if columnTypes, err := s.rows.ColumnTypes(); err == nil {
		for index, columnType := range columnTypes {
			if index < len(types) {
				types[index] = strings.ToUpper(columnType.DatabaseTypeName())
			}
		}
	}
	s.columns, s.types, s.origins = columns, types, make([]domain.ColumnOrigin, len(columns))
	return true, nil
}

type Column struct {
	Schema, Table, Name, DataType string
	Nullable, PrimaryKey          bool
	References                    string
	Default, Generated, Comment   string
}
type Index struct {
	Name            string   `json:"name"`
	Columns         []string `json:"columns"`
	IncludedColumns []string `json:"includedColumns,omitempty"`
	Filter          string   `json:"filter,omitempty"`
	// Method names an index type other than the engine's default, such as
	// a ClickHouse data skipping index's bloom_filter or minmax.
	Method  string `json:"method,omitempty"`
	Unique  bool   `json:"unique"`
	Primary bool   `json:"primary"`
}

// Routine is a procedure, function or scheduled event. Arguments is the
// parameter list as the database writes it ("a integer, b text"); Table says
// the function returns rows, so it is read with SELECT * FROM.
type Routine struct {
	Schema, Name, Kind, Arguments string
	Table                         bool
}

// Object is anything else a schema holds: a type, an extension, a synonym.
// Detail says what it is made of, such as an enum's labels.
type Object struct{ Schema, Kind, Name, Detail string }
type Sequence struct{ Schema, Name string }
type Trigger struct{ Schema, Name, Table, Timing, Event string }
type Schema struct {
	Tables  map[string][]Column
	Indexes map[string][]Index
	Views   map[string]bool
	// Materialized marks the entries of Views that store their rows.
	Materialized map[string]bool
	Objects      []Object
	Routines     []Routine
	Triggers     []Trigger
	Sequences    []Sequence
	Warnings     []string
}

type Manager struct {
	mu       sync.Mutex
	pools    map[string]*sql.DB
	tunnels  map[string]*ssh.Client
	opening  map[string]*poolOpening
	closed   bool
	openPool func(Connection, *ssh.Client) (*sql.DB, error)
	schemas  schemaCache
	origins  originCache
}

type poolOpening struct {
	ready chan struct{}
	db    *sql.DB
	err   error
}

func NewManager() *Manager {
	return &Manager{pools: make(map[string]*sql.DB), tunnels: make(map[string]*ssh.Client), opening: make(map[string]*poolOpening)}
}
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	for key := range m.opening {
		delete(m.opening, key)
	}
	pools, tunnels := m.pools, m.tunnels
	m.pools, m.tunnels = make(map[string]*sql.DB), make(map[string]*ssh.Client)
	m.mu.Unlock()
	var joined error
	for _, db := range pools {
		joined = errors.Join(joined, db.Close())
	}
	for _, tunnel := range tunnels {
		joined = errors.Join(joined, tunnel.Close())
	}
	return joined
}

// Invalidate closes every pool belonging to a saved connection. This prevents
// stale credentials and edited endpoints from accumulating until shutdown.
func (m *Manager) Invalidate(connectionID string) error {
	if connectionID == "" {
		return nil
	}
	m.InvalidateSchema(connectionID)
	invalidateSharedClients(connectionID)
	m.mu.Lock()
	prefix := connectionID + "|"
	var pools []*sql.DB
	var tunnels []*ssh.Client
	for key, db := range m.pools {
		if strings.HasPrefix(key, prefix) {
			pools = append(pools, db)
			delete(m.pools, key)
		}
	}
	for key, tunnel := range m.tunnels {
		if strings.HasPrefix(key, prefix) {
			tunnels = append(tunnels, tunnel)
			delete(m.tunnels, key)
		}
	}
	for key := range m.opening {
		if strings.HasPrefix(key, prefix) {
			delete(m.opening, key)
		}
	}
	m.mu.Unlock()
	var joined error
	for _, db := range pools {
		joined = errors.Join(joined, db.Close())
	}
	for _, tunnel := range tunnels {
		joined = errors.Join(joined, tunnel.Close())
	}
	return joined
}

func (m *Manager) Test(ctx context.Context, connection Connection) error {
	if connection.Engine == "mongodb" {
		return mongoTest(ctx, connection)
	}
	if connection.Engine == "redis" || connection.Engine == "valkey" {
		return redisTest(ctx, connection)
	}
	if connection.Engine == "cassandra" {
		return cassandraTest(ctx, connection)
	}
	if connection.Engine == "elasticsearch" {
		return elasticsearchTest(ctx, connection)
	}
	db, err := m.database(connection)
	if err != nil {
		return err
	}
	return db.PingContext(ctx)
}

func (m *Manager) Execute(ctx context.Context, connection Connection, query string, maxRows int) (Result, error) {
	started := time.Now()
	db, err := m.database(connection)
	if err != nil {
		return Result{}, err
	}
	if returnsRows(query) {
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return Result{}, err
		}
		defer rows.Close()
		result, err := readRows(rows, maxRows)
		result.DurationMS = time.Since(started).Milliseconds()
		return result, err
	}
	execution, err := db.ExecContext(ctx, query)
	if err != nil {
		return Result{}, err
	}
	affected, _ := execution.RowsAffected()
	return Result{RowsAffected: affected, DurationMS: time.Since(started).Milliseconds()}, nil
}

func (m *Manager) Query(ctx context.Context, connection Connection, query string) (*RowStream, error) {
	started := time.Now()
	db, err := m.database(connection)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	origins := m.columnOrigins(ctx, connection, conn, query)
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		conn.Close()
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		// The stream never gets built, so nothing else will give this
		// pinned connection back to the pool.
		conn.Close()
		return nil, err
	}
	return newRowStream(rows, columns, origins, started, conn.Close), nil
}

type Transaction struct {
	tx      *sql.Tx
	conn    *sql.Conn
	manager *Manager
	config  Connection
	cancel  context.CancelFunc
	finish  sync.Once
	started time.Time
}

// Session pins one physical database connection for a native wire-protocol
// client. Unlike an HTTP request, database clients expect SET state, temporary
// objects, prepared/session state, and transactions to survive across commands.
type Session struct {
	conn     *sql.Conn
	manager  *Manager
	config   Connection
	tx       *sql.Tx
	lifetime context.Context
	cancel   context.CancelFunc
	closed   bool
}

func (m *Manager) OpenSession(ctx context.Context, connection Connection) (*Session, error) {
	db, err := m.database(connection)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	return &Session{conn: conn, manager: m, config: connection, lifetime: lifetime, cancel: cancel}, nil
}

func (s *Session) Begin(options TransactionOptions) error {
	if s.config.Engine == "clickhouse" || s.config.Engine == "mongodb" {
		return errors.New("interactive transactions are not supported for this engine")
	}
	if s.closed {
		return errors.New("database session is closed")
	}
	if s.tx != nil {
		return errors.New("transaction is already active")
	}
	txOptions, err := sqlTransactionOptions(options)
	if err != nil {
		return err
	}
	s.tx, err = s.conn.BeginTx(s.lifetime, txOptions)
	return err
}

func (s *Session) InTransaction() bool { return s != nil && s.tx != nil }

func (s *Session) Execute(ctx context.Context, query string, maxRows int) (Result, error) {
	if s == nil || s.closed {
		return Result{}, errors.New("database session is closed")
	}
	started := time.Now()
	if returnsRows(query) {
		var rows *sql.Rows
		var err error
		if s.tx != nil {
			rows, err = s.tx.QueryContext(ctx, query)
		} else {
			rows, err = s.conn.QueryContext(ctx, query)
		}
		if err != nil {
			return Result{}, err
		}
		defer rows.Close()
		result, err := readRows(rows, maxRows)
		result.DurationMS = time.Since(started).Milliseconds()
		return result, err
	}
	var execution sql.Result
	var err error
	if s.tx != nil {
		execution, err = s.tx.ExecContext(ctx, query)
	} else {
		execution, err = s.conn.ExecContext(ctx, query)
	}
	if err != nil {
		return Result{}, err
	}
	affected, _ := execution.RowsAffected()
	return Result{RowsAffected: affected, DurationMS: time.Since(started).Milliseconds()}, nil
}

func (s *Session) Query(ctx context.Context, query string) (*RowStream, error) {
	if s == nil || s.closed {
		return nil, errors.New("database session is closed")
	}
	started := time.Now()
	var rows *sql.Rows
	var err error
	var origins []domain.ColumnOrigin
	if s.tx != nil {
		rows, err = s.tx.QueryContext(ctx, query)
	} else {
		origins = s.manager.columnOrigins(ctx, s.config, s.conn, query)
		rows, err = s.conn.QueryContext(ctx, query)
	}
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return nil, err
	}
	return newRowStream(rows, columns, origins, started, nil), nil
}

func (s *Session) Commit() error {
	if s == nil || s.tx == nil {
		return nil
	}
	err := s.tx.Commit()
	s.tx = nil
	return err
}

func (s *Session) Rollback() error {
	if s == nil || s.tx == nil {
		return nil
	}
	err := s.tx.Rollback()
	s.tx = nil
	return err
}

// discardConn gives a pinned connection back without returning it to the
// pool. A session or a manual transaction can leave settings, variables,
// temporary objects or a cursor behind, and whoever got that connection next
// would inherit them, so it is reported bad and the pool closes it. Raw closes
// the Conn itself once it reports that, which is why the error it hands back
// is the signal rather than a failure.
func discardConn(conn *sql.Conn) error {
	if conn == nil {
		return nil
	}
	if err := conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		return errors.Join(err, conn.Close())
	}
	return nil
}

func (s *Session) Close() error {
	if s == nil || s.closed {
		return nil
	}
	s.closed = true
	var result error
	if s.tx != nil {
		result = s.tx.Rollback()
		s.tx = nil
	}
	s.cancel()
	return errors.Join(result, discardConn(s.conn))
}

func (m *Manager) Begin(ctx context.Context, connection Connection) (*Transaction, error) {
	return m.BeginWithOptions(ctx, connection, TransactionOptions{})
}

type TransactionOptions struct {
	Isolation string
	ReadOnly  bool
}

func (m *Manager) BeginWithOptions(ctx context.Context, connection Connection, options TransactionOptions) (*Transaction, error) {
	if connection.Engine == "clickhouse" || connection.Engine == "mongodb" {
		return nil, errors.New("interactive transactions are not supported for this engine")
	}
	db, err := m.database(connection)
	if err != nil {
		return nil, err
	}
	// Acquire the dedicated connection with the caller's deadline, then give
	// the transaction its own lifetime. Passing the HTTP request context to
	// BeginTx would make database/sql roll the transaction back as soon as the
	// begin handler returns and cancels that request context.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	txOptions, err := sqlTransactionOptions(options)
	if err != nil {
		cancel()
		_ = conn.Close()
		return nil, err
	}
	tx, err := conn.BeginTx(lifetime, txOptions)
	if err != nil {
		cancel()
		_ = conn.Close()
		return nil, err
	}
	return &Transaction{tx: tx, conn: conn, manager: m, config: connection, cancel: cancel, started: time.Now()}, nil
}

func sqlTransactionOptions(options TransactionOptions) (*sql.TxOptions, error) {
	isolation := strings.ToLower(strings.Join(strings.Fields(options.Isolation), " "))
	level := sql.LevelDefault
	switch isolation {
	case "", "default":
	case "read uncommitted":
		level = sql.LevelReadUncommitted
	case "read committed":
		level = sql.LevelReadCommitted
	case "repeatable read":
		level = sql.LevelRepeatableRead
	case "snapshot":
		level = sql.LevelSnapshot
	case "serializable":
		level = sql.LevelSerializable
	default:
		return nil, fmt.Errorf("unsupported transaction isolation level %q", options.Isolation)
	}
	return &sql.TxOptions{Isolation: level, ReadOnly: options.ReadOnly}, nil
}
func (t *Transaction) Execute(ctx context.Context, query string, maxRows int) (Result, error) {
	started := time.Now()
	if returnsRows(query) {
		rows, err := t.tx.QueryContext(ctx, query)
		if err != nil {
			return Result{}, err
		}
		defer rows.Close()
		result, err := readRows(rows, maxRows)
		result.DurationMS = time.Since(started).Milliseconds()
		return result, err
	}
	execution, err := t.tx.ExecContext(ctx, query)
	if err != nil {
		return Result{}, err
	}
	affected, _ := execution.RowsAffected()
	return Result{RowsAffected: affected, DurationMS: time.Since(started).Milliseconds()}, nil
}
func (t *Transaction) Query(ctx context.Context, query string) (*RowStream, error) {
	started := time.Now()
	// Origins let Studio edit rows of the result inside the transaction too.
	origins := t.manager.columnOrigins(ctx, t.config, t.conn, query)
	rows, err := t.tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return nil, err
	}
	return newRowStream(rows, columns, origins, started, nil), nil
}

func newRowStream(rows *sql.Rows, columns []string, origins []domain.ColumnOrigin, started time.Time, release func() error) *RowStream {
	types := make([]string, len(columns))
	if columnTypes, err := rows.ColumnTypes(); err == nil {
		for index, columnType := range columnTypes {
			if index < len(types) {
				types[index] = strings.ToUpper(columnType.DatabaseTypeName())
			}
		}
	}
	if len(origins) != len(columns) {
		origins = make([]domain.ColumnOrigin, len(columns))
	}
	for index, origin := range origins {
		if origin.DataType != "" {
			types[index] = strings.ToUpper(origin.DataType)
		}
	}
	return &RowStream{rows: rows, columns: columns, types: types, origins: origins, started: started, release: release}
}

// columnOrigins resolves the table and column each result column comes from,
// which is what lets Studio edit a result's rows. Every engine answers it
// with a round trip of its own - a prepare, a catalog read, a describe - so
// the answer is cached per connection and statement text and forgotten with
// the schema that it describes.
func (m *Manager) columnOrigins(ctx context.Context, connection Connection, conn *sql.Conn, query string) []domain.ColumnOrigin {
	key := poolKey(connection) + "\x00" + query
	if cached, ok := m.origins.get(key); ok {
		return cached
	}
	origins := m.resolveColumnOrigins(ctx, connection, conn, query)
	if origins != nil {
		m.origins.put(key, origins)
	}
	return origins
}

func (m *Manager) resolveColumnOrigins(ctx context.Context, connection Connection, conn *sql.Conn, query string) []domain.ColumnOrigin {
	switch strings.ToLower(connection.Engine) {
	case "mssql", "sqlserver":
		return mssqlColumnOrigins(ctx, conn, query)
	case "mysql", "mariadb":
		return m.mysqlColumnOrigins(ctx, connection, query)
	case "postgres", "postgresql", "cockroachdb":
	default:
		return nil
	}
	var origins []domain.ColumnOrigin
	_ = conn.Raw(func(driverConn any) error {
		pgConn, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return nil
		}
		description, err := pgConn.Conn().Prepare(ctx, "", query)
		if err != nil {
			return nil
		}
		origins = make([]domain.ColumnOrigin, len(description.Fields))
		describeUnknownTypes(ctx, pgConn.Conn(), description.Fields, origins)
		oids := make(map[uint32]struct{})
		for index, field := range description.Fields {
			if field.TableOID == 0 || field.TableAttributeNumber == 0 {
				origins[index].Expression = true
				continue
			}
			origins[index].Table = fmt.Sprint(field.TableOID)
			origins[index].Column = fmt.Sprint(field.TableAttributeNumber)
			oids[field.TableOID] = struct{}{}
		}
		if len(oids) == 0 {
			return nil
		}
		values := make([]string, 0, len(oids))
		for oid := range oids {
			values = append(values, strconv.FormatUint(uint64(oid), 10))
		}
		catalogSQL := "SELECT c.oid::text,a.attnum::text,n.nspname,c.relname,a.attname FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid WHERE c.oid IN (" + strings.Join(values, ",") + ") AND a.attnum>0 AND NOT a.attisdropped"
		rows, err := pgConn.Conn().Query(ctx, catalogSQL)
		if err != nil {
			return nil
		}
		defer rows.Close()
		resolved := make(map[string]domain.ColumnOrigin)
		for rows.Next() {
			var oid, attribute, schema, table, column string
			if err := rows.Scan(&oid, &attribute, &schema, &table, &column); err != nil {
				return nil
			}
			resolved[oid+":"+attribute] = domain.ColumnOrigin{Schema: schema, Table: table, Column: column, Resolved: true}
		}
		for index, origin := range origins {
			if value, ok := resolved[origin.Table+":"+origin.Column]; ok {
				value.DataType = origin.DataType
				origins[index] = value
			}
		}
		return nil
	})
	return origins
}

// describeUnknownTypes names the types pgx has no name for - PostGIS's
// geometry, an enum, a domain - which it otherwise reports as a bare number.
func describeUnknownTypes(ctx context.Context, conn *pgx.Conn, fields []pgconn.FieldDescription, origins []domain.ColumnOrigin) {
	var values []string
	for _, field := range fields {
		if _, known := conn.TypeMap().TypeForOID(field.DataTypeOID); !known {
			values = append(values, fmt.Sprintf("(%d::oid,%d::int4)", field.DataTypeOID, field.TypeModifier))
		}
	}
	if len(values) == 0 {
		return
	}
	rows, err := conn.Query(ctx, "SELECT o::text,m::text,pg_catalog.format_type(o,m) FROM (VALUES "+strings.Join(values, ",")+") v(o,m)")
	if err != nil {
		return
	}
	defer rows.Close()
	names := make(map[string]string)
	for rows.Next() {
		var oid, modifier, name string
		if rows.Scan(&oid, &modifier, &name) != nil {
			return
		}
		names[oid+":"+modifier] = name
	}
	for index, field := range fields {
		origins[index].DataType = names[fmt.Sprintf("%d:%d", field.DataTypeOID, field.TypeModifier)]
	}
}

// mysqlColumnOrigins asks MySQL to prepare the statement and describe its
// result, which the database/sql driver does not expose. That needs a
// connection of its own, and it has to be reached the same way the pool's is:
// dialing the database's own address would bypass the SSH tunnel the rest of
// the connection goes through, and on a host only the SSH server can reach it
// would fail on every statement.
func (m *Manager) mysqlColumnOrigins(ctx context.Context, connection Connection, query string) []domain.ColumnOrigin {
	address := net.JoinHostPort(connection.Host, strconv.Itoa(connection.Port))
	options := make([]mysqlclient.Option, 0, 1)
	config, err := tlsConfig(connection.TLS, connection.Host)
	if err != nil {
		return nil
	}
	if config != nil {
		options = append(options, func(conn *mysqlclient.Conn) error {
			conn.SetTLSConfig(config)
			return nil
		})
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
	defer cancelDial()
	dial := (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	if connection.SSH.enabled() {
		tunnel := m.tunnel(connection)
		if tunnel == nil {
			return nil
		}
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return tunnelDial(ctx, tunnel, network, addr)
		}
	}
	metadataConn, err := mysqlclient.ConnectWithDialer(dialCtx, "", address, connection.Username, connection.Password, connection.Database, dial, options...)
	if err != nil {
		return nil
	}
	defer metadataConn.Close()
	statement, err := metadataConn.Prepare(query)
	if err != nil {
		return nil
	}
	defer statement.Close()
	fields, err := statement.GetColumnFields()
	if err != nil {
		return nil
	}
	origins := make([]domain.ColumnOrigin, len(fields))
	for index, field := range fields {
		if len(field.OrgTable) == 0 || len(field.OrgName) == 0 {
			origins[index].Expression = true
			continue
		}
		origins[index] = domain.ColumnOrigin{Schema: string(field.Schema), Table: string(field.OrgTable), Column: string(field.OrgName), Resolved: true}
	}
	return origins
}

func mssqlColumnOrigins(ctx context.Context, conn *sql.Conn, query string) []domain.ColumnOrigin {
	const describe = `SELECT column_ordinal,source_schema,source_table,source_column
FROM sys.dm_exec_describe_first_result_set(@tsql,NULL,1)
WHERE is_hidden=0 ORDER BY column_ordinal`
	rows, err := conn.QueryContext(ctx, describe, sql.Named("tsql", query))
	if err != nil {
		return nil
	}
	defer rows.Close()
	origins := make([]domain.ColumnOrigin, 0)
	for rows.Next() {
		var ordinal int
		var schema, table, column sql.NullString
		if err := rows.Scan(&ordinal, &schema, &table, &column); err != nil || ordinal < 1 {
			return nil
		}
		for len(origins) < ordinal {
			origins = append(origins, domain.ColumnOrigin{})
		}
		if schema.Valid && table.Valid && column.Valid {
			origins[ordinal-1] = domain.ColumnOrigin{Schema: schema.String, Table: table.String, Column: column.String, Resolved: true}
		} else {
			origins[ordinal-1].Expression = true
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return origins
}
func (t *Transaction) close(commit bool) error {
	var result error
	t.finish.Do(func() {
		if commit {
			result = t.tx.Commit()
		} else {
			result = t.tx.Rollback()
		}
		t.cancel()
		result = errors.Join(result, discardConn(t.conn))
	})
	return result
}
func (t *Transaction) Commit() error   { return t.close(true) }
func (t *Transaction) Rollback() error { return t.close(false) }

// TransactionState describes whether a manual transaction can continue.
type TransactionState string

const (
	TransactionActive TransactionState = "active"
	// TransactionAborted: PostgreSQL rejects further statements after an
	// error; only rollback is possible and commit applies nothing.
	TransactionAborted TransactionState = "aborted"
	// TransactionLost: the pinned connection is gone (statement cancel,
	// server kill, network failure). The database discards uncommitted work
	// when the session ends, so the transaction cannot be resumed.
	TransactionLost TransactionState = "lost"
)

// State inspects the pinned connection after an error. All three bundled
// drivers close the connection when a statement context is cancelled, so a
// stopped statement inside a transaction also reports TransactionLost.
func (t *Transaction) State() TransactionState {
	state := TransactionActive
	err := t.conn.Raw(func(driverConn any) error {
		if pg, ok := driverConn.(*stdlib.Conn); ok {
			if pg.Conn().IsClosed() {
				state = TransactionLost
			} else if pg.Conn().PgConn().TxStatus() == 'E' {
				state = TransactionAborted
			}
			return nil
		}
		if validator, ok := driverConn.(driver.Validator); ok && !validator.IsValid() {
			state = TransactionLost
		}
		return nil
	})
	if err != nil {
		return TransactionLost
	}
	return state
}

func readRows(rows *sql.Rows, maxRows int) (Result, error) {
	columns, err := rows.Columns()
	if err != nil {
		return Result{}, err
	}
	result := Result{Columns: columns, Rows: make([][]any, 0)}
	types := make([]string, len(columns))
	if columnTypes, err := rows.ColumnTypes(); err == nil {
		for index, columnType := range columnTypes {
			if index < len(types) {
				types[index] = strings.ToUpper(columnType.DatabaseTypeName())
			}
		}
	}
	// One pointer slice for the whole read: the values have to be fresh per
	// row because the result keeps them, the pointers into them do not.
	pointers := make([]any, len(columns))
	for rows.Next() {
		values := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return Result{}, err
		}
		normalizeValues(values, types)
		if maxRows > 0 && len(result.Rows) >= maxRows {
			result.Truncated = true
			break
		}
		result.Rows = append(result.Rows, values)
	}
	return result, rows.Err()
}

// normalizeValues turns driver values into what results, exports and
// generated SQL show: text as strings, binary as \x-prefixed hex, SQL Server
// GUIDs in their usual form, and dates and times as literals every engine
// reads back into the same column type.
func normalizeValues(values []any, types []string) {
	for index, value := range values {
		kind := ""
		if index < len(types) {
			kind = types[index]
		}
		switch v := value.(type) {
		case []byte:
			switch {
			case kind == "UNIQUEIDENTIFIER" && len(v) == 16:
				values[index] = formatGUID(v)
			case !binaryDisplayType(kind) && utf8.Valid(v):
				values[index] = string(v)
			default:
				values[index] = "\\x" + hex.EncodeToString(v)
			}
		case time.Time:
			values[index] = FormatTime(v, kind)
		case float64:
			if special, ok := specialFloat(v); ok {
				values[index] = special
			}
		case fmt.Stringer:
			values[index] = v.String()
		case float32:
			if special, ok := specialFloat(float64(v)); ok {
				values[index] = special
			}
		}
	}
}

// specialFloat names NaN and the infinities, which JSON cannot carry as
// numbers; PostgreSQL reads these names back as the same values.
func specialFloat(value float64) (string, bool) {
	switch {
	case math.IsNaN(value):
		return "NaN", true
	case math.IsInf(value, 1):
		return "Infinity", true
	case math.IsInf(value, -1):
		return "-Infinity", true
	}
	return "", false
}

func binaryDisplayType(kind string) bool {
	if kind == "BIT" {
		return true
	}
	for _, name := range []string{"BINARY", "BYTEA", "BLOB", "IMAGE", "GEOMETRY", "GEOGRAPHY", "HIERARCHYID"} {
		if strings.Contains(kind, name) {
			return true
		}
	}
	return false
}

// formatGUID renders SQL Server's uniqueidentifier bytes, whose first three
// groups are stored little-endian.
func formatGUID(b []byte) string {
	return fmt.Sprintf("%02X%02X%02X%02X-%02X%02X-%02X%02X-%X-%X", b[3], b[2], b[1], b[0], b[5], b[4], b[7], b[6], b[8:10], b[10:16])
}

// FormatTime renders a date or time the way its column type reads it back.
func FormatTime(value time.Time, databaseType string) string {
	switch kind := strings.ToUpper(databaseType); {
	case kind == "DATE":
		return value.Format("2006-01-02")
	case kind == "TIME":
		return value.Format("15:04:05.999999999")
	case strings.Contains(kind, "OFFSET"), kind == "TIMESTAMPTZ", kind == "TIMETZ":
		return value.Format("2006-01-02 15:04:05.999999999-07:00")
	case kind == "":
		return value.Format(time.RFC3339Nano)
	default:
		return value.Format("2006-01-02 15:04:05.999999999")
	}
}

func ReturnsRows(query string) bool {
	if info, err := sqlguard.Parse(query); err == nil {
		if info.Command == sqlguard.Select {
			return true
		}
		if info.Command == sqlguard.Insert || info.Command == sqlguard.Update || info.Command == sqlguard.Delete {
			for _, token := range info.Tokens {
				if token.Depth == 0 && (token.Lower == "returning" || token.Lower == "output") {
					return true
				}
			}
			return false
		}
	}
	query = strings.TrimSpace(strings.TrimLeft(stripLeadingComments(query), "(\ufeff"))
	fields := strings.Fields(strings.ToUpper(query))
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	// CALL runs a procedure whose SELECTs (MySQL, MariaDB) or INOUT
	// parameters (PostgreSQL) come back as results; run as a command, they
	// were read and thrown away.
	case "SELECT", "WITH", "SHOW", "EXPLAIN", "DESCRIBE", "DESC", "PRAGMA", "EXEC", "EXECUTE", "VALUES", "CALL",
		"FROM", "SUMMARIZE", "PIVOT", "PIVOT_WIDER", "UNPIVOT", "PIVOT_LONGER":
		return true
	// MySQL and MariaDB table maintenance answers with a Table/Op/Msg_type/
	// Msg_text row per table; that row is the result (CHECK TABLE reports
	// corruption only there). PostgreSQL's ANALYZE has no TABLE keyword.
	case "ANALYZE", "CHECK", "CHECKSUM", "OPTIMIZE", "REPAIR":
		for _, field := range fields[1:min(len(fields), 4)] {
			if field == "TABLE" || field == "TABLES" {
				return true
			}
		}
		return false
	default:
		return strings.Contains(strings.ToUpper(query), " RETURNING ") || strings.HasSuffix(strings.ToUpper(query), " RETURNING")
	}
}

func returnsRows(query string) bool { return ReturnsRows(query) }

// stripLeadingComments drops -- and /* */ comments before the first word, so
// a script that opens with a note is classified by its statement.
func stripLeadingComments(query string) string {
	for {
		query = strings.TrimLeft(query, " \t\r\n\ufeff")
		switch {
		case strings.HasPrefix(query, "--"):
			end := strings.IndexByte(query, '\n')
			if end < 0 {
				return ""
			}
			query = query[end+1:]
		case strings.HasPrefix(query, "/*"):
			end := strings.Index(query, "*/")
			if end < 0 {
				return ""
			}
			query = query[end+2:]
		default:
			return query
		}
	}
}

// DiscoverHostKey dials the SSH server and returns its host key line, even if
// the credentials are wrong, so it can be trusted before the connection is
// saved. The server presents its host key during the handshake, before
// authentication.
func (m *Manager) DiscoverHostKey(ctx context.Context, config SSHConfig) (string, error) {
	var key string
	client, err := dialSSH(ctx, config, func(line string) { key = line })
	if client != nil {
		_ = client.Close()
	}
	if key != "" {
		return key, nil
	}
	return "", err
}

func (m *Manager) database(connection Connection) (*sql.DB, error) {
	key := poolKey(connection)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errors.New("database manager is closed")
	}
	if db := m.pools[key]; db != nil {
		m.mu.Unlock()
		return db, nil
	}
	if pending := m.opening[key]; pending != nil {
		m.mu.Unlock()
		<-pending.ready
		return pending.db, pending.err
	}
	pending := &poolOpening{ready: make(chan struct{})}
	m.opening[key] = pending
	m.mu.Unlock()
	var tunnel *ssh.Client
	var db *sql.DB
	var err error
	if connection.SSH.enabled() {
		tunnel, err = dialSSH(context.Background(), connection.SSH, nil)
	}
	if err == nil {
		open := m.openPool
		if open == nil {
			open = openDatabase
		}
		db, err = open(connection, tunnel)
	}
	if err == nil {
		poolSize := connection.PoolSize
		if poolSize <= 0 {
			poolSize = 10
		}
		if FileEngine(connection.Engine) {
			poolSize = 1
		}
		db.SetMaxOpenConns(poolSize)
		db.SetMaxIdleConns(poolSize)
		db.SetConnMaxIdleTime(30 * time.Minute)
		db.SetConnMaxLifetime(2 * time.Hour)
	}
	m.mu.Lock()
	if m.closed || m.opening[key] != pending {
		err = errors.New("database connection was invalidated during setup")
	} else if err == nil {
		m.pools[key] = db
		if tunnel != nil {
			m.tunnels[key] = tunnel
		}
	}
	if m.opening[key] == pending {
		delete(m.opening, key)
	}
	if err == nil {
		pending.db = db
	} else {
		pending.err = err
	}
	close(pending.ready)
	m.mu.Unlock()
	if err != nil {
		if db != nil {
			_ = db.Close()
		}
		if tunnel != nil {
			_ = tunnel.Close()
		}
		return nil, err
	}
	return db, nil
}

// openDatabase hands every driver the same *tls.Config through a connector;
// DSN flags meant different verification guarantees on each engine.
func openDatabase(connection Connection, tunnel *ssh.Client) (*sql.DB, error) {
	if FileEngine(connection.Engine) || connection.Engine == "clickhouse" {
		return openAdditional(connection, tunnel)
	}
	switch connection.Engine {
	case "mongodb", "redis", "valkey", "cassandra", "elasticsearch":
		// Reached through the SQL query, explain and transaction routes, which
		// these engines do not have; each runs through its own endpoint.
		return nil, fmt.Errorf("%s has no SQL connection: SQL queries, EXPLAIN and SQL transactions are not available for it", connection.Engine)
	}
	config, err := tlsConfig(connection.TLS, connection.Host)
	if err != nil {
		return nil, err
	}
	_, dsn, err := connectionString(connection)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(connection.Engine) {
	case "postgres", "postgresql", "cockroachdb":
		parsed, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, err
		}
		parsed.TLSConfig, parsed.Fallbacks = config, nil
		if connection.ReadOnly {
			parsed.RuntimeParams["default_transaction_read_only"] = "on"
		}
		if tunnel != nil {
			parsed.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return tunnelDial(ctx, tunnel, network, addr)
			}
		}
		return stdlib.OpenDB(*parsed), nil
	case "mysql", "mariadb":
		parsed, err := gosqlmysql.ParseDSN(dsn)
		if err != nil {
			return nil, err
		}
		parsed.TLS = config
		if connection.ReadOnly {
			if parsed.Params == nil {
				parsed.Params = map[string]string{}
			}
			// MySQL 8 knows only transaction_read_only; MariaDB before 11.1
			// knows only tx_read_only and keeps it as an alias since.
			if strings.EqualFold(connection.Engine, "mariadb") {
				parsed.Params["tx_read_only"] = "1"
			} else {
				parsed.Params["transaction_read_only"] = "1"
			}
		}
		if tunnel != nil {
			// A per-connection network name so each tunnel dials its own server.
			network := "rowset-ssh-" + connection.ID
			gosqlmysql.RegisterDialContext(network, func(ctx context.Context, addr string) (net.Conn, error) {
				return tunnelDial(ctx, tunnel, "tcp", addr)
			})
			parsed.Net = network
		}
		connector, err := gosqlmysql.NewConnector(parsed)
		if err != nil {
			return nil, err
		}
		return sql.OpenDB(connector), nil
	case "mssql", "sqlserver":
		parsed, err := msdsn.Parse(dsn)
		if err != nil {
			return nil, err
		}
		if config != nil {
			parsed.Encryption, parsed.TLSConfig, parsed.HostInCertificateProvided = msdsn.EncryptionRequired, config, true
		}
		connector := mssql.NewConnectorConfig(parsed)
		if tunnel != nil {
			connector.Dialer = sshMSSQLDialer{tunnel}
		}
		return sql.OpenDB(connector), nil
	default:
		return nil, fmt.Errorf("unsupported engine: %s", connection.Engine)
	}
}

// sshMSSQLDialer lets the SQL Server driver dial through the tunnel.
type sshMSSQLDialer struct{ client *ssh.Client }

func (d sshMSSQLDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return tunnelDial(ctx, d.client, network, addr)
}

// connectionString returns a plaintext DSN; openDatabase layers TLS on top.
func connectionString(connection Connection) (string, string, error) {
	hostPort := net.JoinHostPort(connection.Host, fmt.Sprint(connection.Port))
	switch strings.ToLower(connection.Engine) {
	case "postgres", "postgresql", "cockroachdb":
		u := &url.URL{Scheme: "postgres", User: url.UserPassword(connection.Username, connection.Password), Host: hostPort, Path: "/" + connection.Database}
		q := u.Query()
		q.Set("sslmode", "disable")
		u.RawQuery = q.Encode()
		return "pgx", u.String(), nil
	case "mysql", "mariadb":
		cfg := gosqlmysql.NewConfig()
		cfg.User = connection.Username
		cfg.Passwd = connection.Password
		cfg.Net = "tcp"
		cfg.Addr = hostPort
		cfg.DBName = connection.Database
		cfg.ParseTime = true
		cfg.Timeout = 10 * time.Second
		cfg.ReadTimeout = 24 * time.Hour
		cfg.WriteTimeout = 24 * time.Hour
		return "mysql", cfg.FormatDSN(), nil
	case "mssql", "sqlserver":
		u := &url.URL{Scheme: "sqlserver", User: url.UserPassword(connection.Username, connection.Password), Host: hostPort}
		q := u.Query()
		q.Set("database", connection.Database)
		q.Set("encrypt", "disable")
		u.RawQuery = q.Encode()
		return "sqlserver", u.String(), nil
	default:
		return "", "", fmt.Errorf("unsupported engine: %s", connection.Engine)
	}
}

func poolKey(connection Connection) string {
	digest := sha256.Sum256([]byte(connection.Password))
	ssh := sha256.Sum256([]byte(connection.SSH.Host + "|" + fmt.Sprint(connection.SSH.Port) + "|" + connection.SSH.User + "|" + connection.SSH.AuthMethod + "|" + connection.SSH.Password + "|" + connection.SSH.PrivateKey + "|" + connection.SSH.Passphrase + "|" + connection.SSH.KnownHost))
	return fmt.Sprintf("%s|%s:%s:%d/%s/%s/%x/%s/%d/%x/%t", connection.ID, connection.Engine, connection.Host, connection.Port, connection.Database, connection.Username, digest[:8], connection.TLS.digest(), connection.PoolSize, ssh[:8], connection.ReadOnly)
}
