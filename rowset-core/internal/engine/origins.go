package engine

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	mysqlclient "github.com/go-mysql-org/go-mysql/client"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
)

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
