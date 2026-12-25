package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gocql/gocql"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
	"golang.org/x/crypto/ssh"
	"gopkg.in/inf.v0"
)

type cassandraSSHDialer struct{ client *ssh.Client }

func (d cassandraSSHDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return tunnelDial(ctx, d.client, network, addr)
}

// cassandraSession returns the shared session for a connection and keyspace
// (see sharedClients) and the release every caller must defer. Building a
// session discovers the ring and opens a connection to every node, which
// is far too slow to repeat for each request.
func cassandraSession(ctx context.Context, connection Connection, keyspace string) (*gocql.Session, func(), error) {
	key := fmt.Sprintf("%s|%s|%s|%d|%s", poolKey(connection), strings.Join(connection.ContactPoints, ","), connection.CassandraConsistency, connection.CassandraPageSize, keyspace)
	return cassandraClients.checkout(key, func() (*gocql.Session, *ssh.Client, error) {
		return openCassandraSession(ctx, connection, keyspace)
	})
}

func openCassandraSession(ctx context.Context, connection Connection, keyspace string) (*gocql.Session, *ssh.Client, error) {
	hosts := connection.ContactPoints
	if len(hosts) == 0 {
		hosts = []string{connection.Host}
	}
	cluster := gocql.NewCluster(hosts...)
	cluster.Port = connection.Port
	consistency := connection.CassandraConsistency
	if consistency == "" {
		consistency = "QUORUM"
	}
	parsedConsistency, err := gocql.ParseConsistencyWrapper(consistency)
	if err != nil {
		return nil, nil, fmt.Errorf("Cassandra consistency: %w", err)
	}
	cluster.Consistency = parsedConsistency
	if connection.CassandraPageSize > 0 {
		cluster.PageSize = connection.CassandraPageSize
	}
	cluster.ConnectTimeout = 10 * time.Second
	cluster.Timeout = 24 * time.Hour
	if keyspace != "" {
		cluster.Keyspace = keyspace
	}
	if connection.Username != "" {
		cluster.Authenticator = gocql.PasswordAuthenticator{Username: connection.Username, Password: connection.Password}
	}
	if connection.TLS.Mode != TLSDisable && connection.TLS.Mode != "" {
		config, err := tlsConfig(connection.TLS, connection.Host)
		if err != nil {
			return nil, nil, err
		}
		cluster.SslOpts = &gocql.SslOptions{Config: config}
	}
	var tunnel *ssh.Client
	if connection.SSH.enabled() {
		tunnel, err = dialSSH(ctx, connection.SSH, nil)
		if err != nil {
			return nil, nil, err
		}
		cluster.Dialer = cassandraSSHDialer{client: tunnel}
	}
	session, err := cluster.CreateSession()
	if err != nil && cluster.Keyspace != "" && errors.Is(err, gocql.ErrNoConnectionsStarted) {
		err = cassandraMissingKeyspace(cluster, err)
	}
	if err != nil {
		if tunnel != nil {
			_ = tunnel.Close()
		}
		return nil, nil, plainServerHint(connection, err)
	}
	return session, tunnel, nil
}

// cassandraMissingKeyspace names a keyspace that does not exist: gocql only
// says "no connections were made when creating the session", which reads
// like a network problem.
func cassandraMissingKeyspace(cluster *gocql.ClusterConfig, original error) error {
	keyspace := cluster.Keyspace
	cluster.Keyspace = ""
	defer func() { cluster.Keyspace = keyspace }()
	session, err := cluster.CreateSession()
	if err != nil {
		return original
	}
	defer session.Close()
	var name string
	switch err := session.Query("SELECT keyspace_name FROM system_schema.keyspaces WHERE keyspace_name = ?", keyspace).Scan(&name); {
	case errors.Is(err, gocql.ErrNotFound):
		return fmt.Errorf("keyspace %q does not exist: create it, or pick another keyspace", keyspace)
	default:
		return original
	}
}

func cassandraTest(ctx context.Context, connection Connection) error {
	session, cleanup, err := cassandraSession(ctx, connection, "")
	if err != nil {
		return err
	}
	defer cleanup()
	return session.Query("SELECT cluster_name FROM system.local").WithContext(ctx).Exec()
}

func cassandraDatabases(ctx context.Context, connection Connection) ([]string, error) {
	session, cleanup, err := cassandraSession(ctx, connection, "")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	iter := session.Query("SELECT keyspace_name FROM system_schema.keyspaces").WithContext(ctx).Iter()
	var result []string
	var name string
	for iter.Scan(&name) {
		result = append(result, name)
	}
	return result, iter.Close()
}

// cassandraSchema reports each keyspace's tables and columns as one flat
// schema; Cassandra has no cross-keyspace catalog view, so every keyspace's
// tables are read and merged the way Rowset already merges schemas elsewhere.
func cassandraSchema(ctx context.Context, connection Connection) (Schema, error) {
	result := Schema{Tables: map[string][]Column{}, Indexes: map[string][]Index{}, Views: map[string]bool{}}
	keyspace := strings.TrimSpace(connection.Database)
	if keyspace == "" || keyspace == "system" {
		return result, errors.New("choose a keyspace (Database field) to browse its tables")
	}
	session, cleanup, err := cassandraSession(ctx, connection, "")
	if err != nil {
		return result, err
	}
	defer cleanup()
	iter := session.Query("SELECT table_name, column_name, type, kind FROM system_schema.columns WHERE keyspace_name = ?", keyspace).WithContext(ctx).Iter()
	var table, column, kind, colKind string
	for iter.Scan(&table, &column, &kind, &colKind) {
		key := tableKey(keyspace, table)
		result.Tables[key] = append(result.Tables[key], Column{Schema: keyspace, Table: table, Name: column, DataType: kind, PrimaryKey: colKind == "partition_key" || colKind == "clustering", Nullable: colKind == "regular" || colKind == "static"})
	}
	if err := iter.Close(); err != nil {
		return result, err
	}
	indexIter := session.Query("SELECT table_name, index_name, options FROM system_schema.indexes WHERE keyspace_name = ?", keyspace).WithContext(ctx).Iter()
	var idxTable, idxName string
	var idxOptions map[string]string
	for indexIter.Scan(&idxTable, &idxName, &idxOptions) {
		// A CUSTOM index (e.g. a SASI/SAI index) may target an expression
		// rather than a plain column, or have no "target" at all; skip those
		// rather than showing a misleading column list.
		target := strings.Trim(idxOptions["target"], `"`)
		if target == "" || strings.ContainsAny(target, "(),") {
			continue
		}
		key := tableKey(keyspace, idxTable)
		result.Indexes[key] = append(result.Indexes[key], Index{Name: idxName, Columns: []string{target}})
	}
	if err := indexIter.Close(); err != nil {
		return result, err
	}
	// Materialized views are regular tables under the hood (their columns
	// were already picked up by the query above under their own name); this
	// just marks which table names are actually views.
	viewIter := session.Query("SELECT view_name FROM system_schema.views WHERE keyspace_name = ?", keyspace).WithContext(ctx).Iter()
	var viewName string
	for viewIter.Scan(&viewName) {
		result.Views[tableKey(keyspace, viewName)] = true
	}
	return result, viewIter.Close()
}

type CassandraQueryInput struct {
	Keyspace string `json:"keyspace"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
}

// CassandraQuery runs a policy-cleared CQL statement and returns SELECT rows
// in the same shape as a SQL result grid.
func (m *Manager) CassandraQuery(ctx context.Context, connection Connection, input CassandraQueryInput) (Result, error) {
	if input.Limit <= 0 || input.Limit > 10000 {
		input.Limit = 1000
	}
	session, cleanup, err := cassandraSession(ctx, connection, input.Keyspace)
	if err != nil {
		return Result{}, err
	}
	defer cleanup()
	started := time.Now()
	info, err := sqlguard.ParseCQL(input.Query)
	if err != nil {
		return Result{}, err
	}
	if info.Kind != sqlguard.Select {
		err = session.Query(input.Query).WithContext(ctx).Exec()
		return Result{DurationMS: time.Since(started).Milliseconds()}, err
	}
	pageSize := connection.CassandraPageSize
	if pageSize <= 0 || pageSize > input.Limit {
		pageSize = input.Limit
	}
	iter := session.Query(input.Query).WithContext(ctx).PageSize(pageSize).Iter()
	columns := iter.Columns()
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.Name
	}
	result := Result{Columns: names}
	scanner := newCassandraRowScanner(iter)
	for {
		values, ok := scanner.scan()
		if !ok {
			break
		}
		for i := range values {
			values[i] = jsonSafe(values[i])
		}
		result.Rows = append(result.Rows, values)
		if len(result.Rows) >= input.Limit {
			result.Truncated = true
			break
		}
	}
	result.DurationMS = time.Since(started).Milliseconds()
	if err := iter.Close(); err != nil && !result.Truncated {
		return result, err
	}
	return result, nil
}

// cassandraRowScanner reads rows in column order and keeps NULL apart from
// zero values. gocql's MapScan turns a NULL int into 0 and a NULL text into
// "", which showed missing values as data and made row backups restore them
// as 0; it also keys by name, so a column selected twice or a tuple was lost.
type cassandraRowScanner struct {
	iter   *gocql.Iter
	dests  []any // a **T per scan target, so a NULL leaves the *T nil
	widths []int // scan targets per column: a tuple takes one per element
}

func newCassandraRowScanner(iter *gocql.Iter) *cassandraRowScanner {
	scanner := &cassandraRowScanner{iter: iter}
	for _, column := range iter.Columns() {
		if tuple, ok := column.TypeInfo.(gocql.TupleTypeInfo); ok {
			for _, element := range tuple.Elems {
				scanner.dests = append(scanner.dests, nullableCassandraDest(element))
			}
			scanner.widths = append(scanner.widths, len(tuple.Elems))
			continue
		}
		scanner.dests = append(scanner.dests, nullableCassandraDest(column.TypeInfo))
		scanner.widths = append(scanner.widths, 1)
	}
	return scanner
}

func nullableCassandraDest(info gocql.TypeInfo) any {
	zero, err := info.NewWithError()
	if err != nil || zero == nil {
		zero = new([]byte) // a type gocql has no Go mapping for: keep the raw bytes
	}
	return reflect.New(reflect.TypeOf(zero)).Interface()
}

func (s *cassandraRowScanner) scan() ([]any, bool) {
	if !s.iter.Scan(s.dests...) {
		return nil, false
	}
	values := make([]any, 0, len(s.widths))
	next := 0
	for _, width := range s.widths {
		if width == 1 {
			values = append(values, nullableCassandraValue(s.dests[next]))
		} else {
			// gocql scans a NULL tuple as all-NULL elements; show it as NULL.
			items, null := make([]any, width), true
			for i := range items {
				items[i] = nullableCassandraValue(s.dests[next+i])
				null = null && items[i] == nil
			}
			if null {
				values = append(values, nil)
			} else {
				values = append(values, items)
			}
		}
		next += width
	}
	return values, true
}

func nullableCassandraValue(dest any) any {
	pointer := reflect.ValueOf(dest).Elem()
	if pointer.IsNil() {
		return nil
	}
	value := pointer.Elem().Interface()
	pointer.Set(reflect.Zero(pointer.Type())) // the next row must not inherit it
	return value
}

// jsonSafe converts Cassandra-specific types (gocql.UUID, []byte, time.Time)
// into values the existing JSON/CSV export path already knows how to render.
func jsonSafe(v any) any {
	switch x := v.(type) {
	case gocql.UUID:
		return x.String()
	case []byte:
		raw, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprintf("%x", x)
		}
		return string(raw)
	default:
		return v
	}
}

// CassandraValue is one captured cell for row-backup storage: Kind picks
// the literal syntax a restore writes it back with (see rowbackup_cassandra.go
// in package api), Value is always text so the payload is plain JSON.
type CassandraValue struct {
	Kind  string
	Value string
}

// encodeCassandraValue captures a scanned value in a form a row backup can
// store as JSON and later turn back into a CQL literal. It only needs to
// round-trip the types cassandraColumnRoundTrippable allows.
func encodeCassandraValue(raw any) CassandraValue {
	if raw == nil {
		return CassandraValue{Kind: "null"}
	}
	switch v := raw.(type) {
	case gocql.UUID:
		return CassandraValue{Kind: "uuid", Value: v.String()}
	case []byte:
		return CassandraValue{Kind: "bytes", Value: base64.StdEncoding.EncodeToString(v)}
	case bool:
		return CassandraValue{Kind: "bool", Value: strconv.FormatBool(v)}
	case time.Time:
		return CassandraValue{Kind: "time", Value: v.UTC().Format(time.RFC3339Nano)}
	case net.IP:
		return CassandraValue{Kind: "text", Value: v.String()}
	case *inf.Dec:
		if v == nil {
			return CassandraValue{Kind: "null"}
		}
		return CassandraValue{Kind: "num", Value: v.String()}
	case *big.Int:
		if v == nil {
			return CassandraValue{Kind: "null"}
		}
		return CassandraValue{Kind: "num", Value: v.String()}
	case string:
		return CassandraValue{Kind: "text", Value: v}
	default:
		// int/int8/int16/int32/int64/float32/float64: gocql's own default
		// Go mapping for the remaining round-trippable numeric types.
		return CassandraValue{Kind: "num", Value: fmt.Sprint(v)}
	}
}

// CassandraSelectRaw runs a read-only SELECT for row-backup capture: unlike
// CassandraQuery, values keep their driver type (via encodeCassandraValue)
// instead of being flattened for JSON display.
func (m *Manager) CassandraSelectRaw(ctx context.Context, connection Connection, keyspace, query string, limit int) (columns []string, rows [][]CassandraValue, truncated bool, err error) {
	session, cleanup, err := cassandraSession(ctx, connection, keyspace)
	if err != nil {
		return nil, nil, false, err
	}
	defer cleanup()
	iter := session.Query(query).WithContext(ctx).Iter()
	cols := iter.Columns()
	columns = make([]string, len(cols))
	for i, c := range cols {
		columns[i] = c.Name
	}
	scanner := newCassandraRowScanner(iter)
	for {
		scanned, ok := scanner.scan()
		if !ok {
			break
		}
		values := make([]CassandraValue, len(scanned))
		for i, value := range scanned {
			values[i] = encodeCassandraValue(value)
		}
		rows = append(rows, values)
		if len(rows) >= limit {
			truncated = true
			break
		}
	}
	if closeErr := iter.Close(); closeErr != nil && !truncated {
		err = closeErr
	}
	return columns, rows, truncated, err
}

// cassandraColumnRoundTrippable is the set of CQL types row backups know how
// to capture and restore as a literal (see cassandraLiteral in package api).
// Collections, tuples, UDTs, counters, duration, date and time-of-day are
// deliberately left out rather than guessed at: a wrong literal would
// silently corrupt the restored row.
func cassandraColumnRoundTrippable(t gocql.Type) bool {
	switch t {
	case gocql.TypeAscii, gocql.TypeText, gocql.TypeVarchar,
		gocql.TypeInt, gocql.TypeBigInt, gocql.TypeSmallInt, gocql.TypeTinyInt,
		gocql.TypeBoolean, gocql.TypeUUID, gocql.TypeTimeUUID, gocql.TypeTimestamp,
		gocql.TypeBlob, gocql.TypeFloat, gocql.TypeDouble, gocql.TypeDecimal,
		gocql.TypeVarint, gocql.TypeInet:
		return true
	default:
		return false
	}
}

// CassandraColumnInfo is one column's shape, as row-backup capture needs it.
type CassandraColumnInfo struct {
	Name string
	// "partition_key", "clustering", "regular" or "static".
	Kind string
	// The CQL type name (gocql's own name for it, e.g. "text", "int", "blob").
	Type      string
	Supported bool
}

// CassandraTableInfo is a table's row-backup-relevant metadata: its primary
// key in column order (partition key components, then clustering columns),
// and every column's type and whether row backups can round-trip it.
type CassandraTableInfo struct {
	PrimaryKey []string
	Columns    []CassandraColumnInfo
	IsCounter  bool
}

func (m *Manager) CassandraTableInfo(ctx context.Context, connection Connection, keyspace, table string) (CassandraTableInfo, error) {
	var info CassandraTableInfo
	session, cleanup, err := cassandraSession(ctx, connection, keyspace)
	if err != nil {
		return info, err
	}
	defer cleanup()
	metadata, err := session.KeyspaceMetadata(keyspace)
	if err != nil {
		return info, err
	}
	tableMetadata := metadata.Tables[table]
	if tableMetadata == nil {
		return info, fmt.Errorf("table %q not found in keyspace %q", table, keyspace)
	}
	for _, col := range tableMetadata.PartitionKey {
		info.PrimaryKey = append(info.PrimaryKey, col.Name)
	}
	for _, col := range tableMetadata.ClusteringColumns {
		info.PrimaryKey = append(info.PrimaryKey, col.Name)
	}
	for _, name := range tableMetadata.OrderedColumns {
		col := tableMetadata.Columns[name]
		kind := "regular"
		switch col.Kind {
		case gocql.ColumnPartitionKey:
			kind = "partition_key"
		case gocql.ColumnClusteringKey:
			kind = "clustering"
		case gocql.ColumnStatic:
			kind = "static"
		}
		typ := col.Type.Type()
		if typ == gocql.TypeCounter {
			info.IsCounter = true
		}
		info.Columns = append(info.Columns, CassandraColumnInfo{Name: name, Kind: kind, Type: typ.String(), Supported: cassandraColumnRoundTrippable(typ)})
	}
	return info, nil
}

// ErrCQLExportUnsupported identifies tables that cannot be restored with
// Cassandra's INSERT JSON syntax (notably counter tables and views).
var ErrCQLExportUnsupported = errors.New("CQL INSERT export is not available for this table")

func (m *Manager) ValidateCassandraCQLExport(ctx context.Context, connection Connection, keyspace, table string) error {
	session, cleanup, err := cassandraSession(ctx, connection, keyspace)
	if err != nil {
		return err
	}
	defer cleanup()
	metadata, err := session.KeyspaceMetadata(keyspace)
	if err != nil {
		return err
	}
	item := metadata.Tables[table]
	if item == nil {
		return fmt.Errorf("%w: %s is not a base table", ErrCQLExportUnsupported, table)
	}
	for _, column := range item.Columns {
		if column.Type.Type() == gocql.TypeCounter {
			return fmt.Errorf("%w: counter tables require UPDATE rather than INSERT", ErrCQLExportUnsupported)
		}
	}
	return nil
}

func cassandraDDL(ctx context.Context, connection Connection, kind, keyspace, name string) (string, error) {
	if kind != "table" {
		return "", fmt.Errorf("no definition available for Cassandra %s objects", kind)
	}
	if keyspace == "" {
		keyspace = connection.Database
	}
	session, cleanup, err := cassandraSession(ctx, connection, keyspace)
	if err != nil {
		return "", err
	}
	defer cleanup()
	// The driver refreshes its schema cache after a schema change event, so a
	// table created a moment ago can be missing for a short while.
	var table *gocql.TableMetadata
	for attempt := 0; ; attempt++ {
		metadata, err := session.KeyspaceMetadata(keyspace)
		if err != nil {
			return "", err
		}
		if table = metadata.Tables[name]; table != nil {
			break
		}
		if attempt == 10 {
			return "", errors.New("object not found")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	quote := func(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
	columns := make([]string, 0, len(table.OrderedColumns)+1)
	for _, columnName := range table.OrderedColumns {
		column := table.Columns[columnName]
		// The schema's own type text keeps frozen<…>, which the parsed
		// TypeInfo drops (a frozen collection re-created unfrozen changes
		// how it is written).
		typeName := column.Validator
		if typeName == "" || strings.HasPrefix(typeName, "org.apache.") {
			typeName = cqlTypeName(column.Type)
		}
		line := "  " + quote(column.Name) + " " + typeName
		if column.Kind == gocql.ColumnStatic {
			line += " STATIC"
		}
		columns = append(columns, line)
	}
	partition := make([]string, len(table.PartitionKey))
	for i, column := range table.PartitionKey {
		partition[i] = quote(column.Name)
	}
	clustering := make([]string, len(table.ClusteringColumns))
	clusteringOrder := make([]string, len(table.ClusteringColumns))
	for i, column := range table.ClusteringColumns {
		clustering[i] = quote(column.Name)
		order := "ASC"
		if strings.EqualFold(column.ClusteringOrder, "desc") {
			order = "DESC"
		}
		clusteringOrder[i] = quote(column.Name) + " " + order
	}
	primary := strings.Join(partition, ", ")
	if len(partition) > 1 {
		primary = "(" + primary + ")"
	}
	if len(clustering) > 0 {
		primary += ", " + strings.Join(clustering, ", ")
	}
	columns = append(columns, "  PRIMARY KEY ("+primary+")")
	ddl := "CREATE TABLE " + quote(keyspace) + "." + quote(name) + " (\n" + strings.Join(columns, ",\n") + "\n)"
	if len(clusteringOrder) > 0 {
		ddl += "\nWITH CLUSTERING ORDER BY (" + strings.Join(clusteringOrder, ", ") + ")"
	}
	ddl += ";"
	indexes := session.Query("SELECT index_name, kind, options FROM system_schema.indexes WHERE keyspace_name = ? AND table_name = ?", keyspace, name).WithContext(ctx).Iter()
	var indexName, indexKind string
	var options map[string]string
	for indexes.Scan(&indexName, &indexKind, &options) {
		ddl += "\n" + cassandraIndexDDL(quote, keyspace, name, indexName, indexKind, options)
		options = nil
	}
	if err := indexes.Close(); err != nil {
		return "", err
	}
	return ddl, nil
}

// cassandraIndexDDL writes a secondary index as DESCRIBE does. target is the
// indexed column, or keys(col)/values(col)/entries(col)/full(col) for a
// collection, already quoted where the column name needs it.
func cassandraIndexDDL(quote func(string) string, keyspace, table, name, kind string, options map[string]string) string {
	statement := "CREATE "
	if kind == "CUSTOM" {
		statement += "CUSTOM "
	}
	statement += "INDEX " + quote(name) + " ON " + quote(keyspace) + "." + quote(table) + " (" + options["target"] + ")"
	if kind == "CUSTOM" && options["class_name"] != "" {
		statement += " USING '" + strings.ReplaceAll(options["class_name"], "'", "''") + "'"
	}
	return statement + ";"
}

func cqlTypeName(info gocql.TypeInfo) string {
	switch value := info.(type) {
	case gocql.CollectionType:
		if value.Type() == gocql.TypeMap {
			return "map<" + cqlTypeName(value.Key) + ", " + cqlTypeName(value.Elem) + ">"
		}
		return value.Type().String() + "<" + cqlTypeName(value.Elem) + ">"
	case gocql.TupleTypeInfo:
		parts := make([]string, len(value.Elems))
		for i, item := range value.Elems {
			parts[i] = cqlTypeName(item)
		}
		return "tuple<" + strings.Join(parts, ", ") + ">"
	case gocql.UDTTypeInfo:
		return `"` + strings.ReplaceAll(value.Name, `"`, `""`) + `"`
	default:
		return info.Type().String()
	}
}

func (m *Manager) CassandraImport(ctx context.Context, connection Connection, keyspace, table string, columns []string, rows [][]any) error {
	session, cleanup, err := cassandraSession(ctx, connection, keyspace)
	if err != nil {
		return err
	}
	defer cleanup()
	metadata, err := session.KeyspaceMetadata(keyspace)
	if err != nil {
		return err
	}
	tableMetadata := metadata.Tables[table]
	if tableMetadata == nil {
		return errors.New("import table not found")
	}
	quote := func(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }
	quoted := make([]string, len(columns))
	placeholders := make([]string, len(columns))
	for i, column := range columns {
		if tableMetadata.Columns[column] == nil {
			return fmt.Errorf("import column %q not found", column)
		}
		quoted[i], placeholders[i] = quote(column), "?"
	}
	statement := "INSERT INTO " + quote(keyspace) + "." + quote(table) + " (" + strings.Join(quoted, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
	batch := session.NewBatch(gocql.LoggedBatch).WithContext(ctx)
	for rowIndex, row := range rows {
		values := make([]any, len(row))
		for i, raw := range row {
			if raw == nil {
				continue
			}
			value, convertErr := cassandraImportValue(fmt.Sprint(raw), tableMetadata.Columns[columns[i]].Type.Type())
			if convertErr != nil {
				return fmt.Errorf("row %d column %s: %w", rowIndex+1, columns[i], convertErr)
			}
			values[i] = value
		}
		batch.Query(statement, values...)
	}
	return session.ExecuteBatch(batch)
}

func cassandraImportValue(value string, typ gocql.Type) (any, error) {
	switch typ {
	case gocql.TypeInt:
		parsed, err := strconv.ParseInt(value, 10, 32)
		return int(parsed), err
	case gocql.TypeBigInt, gocql.TypeCounter:
		return strconv.ParseInt(value, 10, 64)
	case gocql.TypeSmallInt:
		parsed, err := strconv.ParseInt(value, 10, 16)
		return int16(parsed), err
	case gocql.TypeTinyInt:
		parsed, err := strconv.ParseInt(value, 10, 8)
		return int8(parsed), err
	case gocql.TypeFloat:
		parsed, err := strconv.ParseFloat(value, 32)
		return float32(parsed), err
	case gocql.TypeDouble:
		return strconv.ParseFloat(value, 64)
	case gocql.TypeBoolean:
		return strconv.ParseBool(value)
	case gocql.TypeTimestamp:
		return time.Parse(time.RFC3339Nano, value)
	case gocql.TypeUUID, gocql.TypeTimeUUID:
		return gocql.ParseUUID(value)
	case gocql.TypeBlob:
		return []byte(value), nil
	default:
		return value, nil
	}
}
