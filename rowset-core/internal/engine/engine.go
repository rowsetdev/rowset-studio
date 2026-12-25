package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	gosqlmysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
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
