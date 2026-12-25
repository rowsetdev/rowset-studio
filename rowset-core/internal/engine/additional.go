package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"golang.org/x/crypto/ssh"
	_ "modernc.org/sqlite"
)

func FileEngine(name string) bool { return name == "sqlite" || name == "duckdb" }
func AdditionalEngine(name string) bool {
	return FileEngine(name) || name == "clickhouse" || name == "mongodb" || name == "redis" || name == "valkey" || name == "cassandra" || name == "elasticsearch"
}

// Open existing files only. A mistyped path must never silently create a DB.
func ValidateDatabaseFile(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "?\x00") {
		return errors.New("choose an absolute path to an existing database file (without URI options)")
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("database file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("database path must be a regular file")
	}
	return nil
}

func openAdditional(connection Connection, tunnel *ssh.Client) (*sql.DB, error) {
	if FileEngine(connection.Engine) {
		if tunnel != nil {
			return nil, errors.New("local database files do not use SSH")
		}
		if err := ValidateDatabaseFile(connection.Database); err != nil {
			return nil, err
		}
		if connection.Engine == "duckdb" {
			return openDuckDB(connection.Database)
		}
		uri := (&url.URL{Scheme: "file", Path: connection.Database}).String()
		options := "?mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
		if connection.ReadOnly {
			// query_only refuses every write on the connection, triggers and
			// PRAGMA assignments included.
			options += "&_pragma=query_only(1)"
		}
		return sql.Open("sqlite", uri+options)
	}
	tls, err := tlsConfig(connection.TLS, connection.Host)
	if err != nil {
		return nil, err
	}
	opts := &clickhouse.Options{Addr: []string{net.JoinHostPort(connection.Host, fmt.Sprint(connection.Port))}, Auth: clickhouse.Auth{Database: connection.Database, Username: connection.Username, Password: connection.Password}, TLS: tls, DialTimeout: 10 * time.Second, ReadTimeout: 24 * time.Hour}
	if tunnel != nil {
		opts.DialContext = func(ctx context.Context, addr string) (net.Conn, error) { return tunnelDial(ctx, tunnel, "tcp", addr) }
	}
	return clickhouse.OpenDB(opts), nil
}

func additionalSchema(ctx context.Context, db *sql.DB, connection Connection) (Schema, error) {
	result := Schema{Tables: map[string][]Column{}, Indexes: map[string][]Index{}, Views: map[string]bool{}, Materialized: map[string]bool{}}
	if connection.Engine == "sqlite" {
		return sqliteSchema(ctx, db, result)
	}
	query := `SELECT table_schema,table_name,column_name,data_type,is_nullable,column_default FROM information_schema.columns WHERE table_catalog=current_database() ORDER BY table_schema,table_name,ordinal_position`
	if connection.Engine == "clickhouse" {
		query = `SELECT database,table,name,type,if(startsWith(type,'Nullable('),'YES','NO'),default_expression FROM system.columns WHERE database=currentDatabase() ORDER BY database,table,position`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var schema, table, name, kind, nullable string
		var def sql.NullString
		if err = rows.Scan(&schema, &table, &name, &kind, &nullable, &def); err != nil {
			rows.Close()
			return result, err
		}
		key := tableKey(schema, table)
		result.Tables[key] = append(result.Tables[key], Column{Schema: schema, Table: table, Name: name, DataType: kind, Nullable: nullable == "YES", Default: def.String})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	viewQuery := `SELECT table_schema,table_name,0 FROM information_schema.views WHERE table_catalog=current_database()`
	if connection.Engine == "clickhouse" {
		viewQuery = `SELECT database,name,toInt64(engine='MaterializedView') FROM system.tables WHERE database=currentDatabase() AND engine IN ('View','MaterializedView','LiveView','WindowView')`
	}
	views, err := db.QueryContext(ctx, viewQuery)
	if err != nil {
		return result, err
	}
	defer views.Close()
	for views.Next() {
		var schema, name string
		var materialized int64
		if err := views.Scan(&schema, &name, &materialized); err != nil {
			return result, err
		}
		result.Views[tableKey(schema, name)] = true
		if materialized == 1 {
			result.Materialized[tableKey(schema, name)] = true
		}
	}
	if err := views.Err(); err != nil {
		return result, err
	}
	if connection.Engine == "duckdb" {
		if err := loadDuckDBConstraints(ctx, db, &result); err != nil {
			result.Warnings = append(result.Warnings, metadataWarning("primary-key and foreign-key", err))
		}
		if err := loadDuckDBIndexes(ctx, db, &result); err != nil {
			result.Warnings = append(result.Warnings, metadataWarning("index", err))
		}
		if err := loadDuckDBObjects(ctx, db, &result); err != nil {
			result.Warnings = append(result.Warnings, metadataWarning("macro, sequence and type", err))
		}
	}
	if connection.Engine == "clickhouse" {
		// ClickHouse has no enforced foreign keys, so there's nothing missing
		// to warn about there - only primary/sorting key metadata applies.
		if err := loadClickHouseKeys(ctx, db, &result); err != nil {
			result.Warnings = append(result.Warnings, metadataWarning("primary-key", err))
		}
		if err := loadClickHouseSkippingIndexes(ctx, db, &result); err != nil {
			result.Warnings = append(result.Warnings, metadataWarning("data skipping index", err))
		}
		if err := loadClickHouseFunctions(ctx, db, connection.Database, &result); err != nil {
			result.Warnings = append(result.Warnings, metadataWarning("function", err))
		}
	}
	return result, nil
}

func additionalDDL(ctx context.Context, db *sql.DB, connection Connection, kind, schema, name string) (string, error) {
	var statement string
	switch connection.Engine {
	case "sqlite":
		if schema != "" && schema != "main" {
			return "", errors.New("only the main file schema is available")
		}
		err := db.QueryRowContext(ctx, `SELECT sql FROM main.sqlite_schema WHERE name=? AND type=?`, name, kind).Scan(&statement)
		return statement, err
	case "duckdb":
		query := `SELECT sql FROM duckdb_tables() WHERE database_name=current_database() AND schema_name=? AND table_name=?`
		if kind == "view" {
			query = `SELECT sql FROM duckdb_views() WHERE database_name=current_database() AND schema_name=? AND view_name=?`
		}
		switch kind {
		case "table", "view":
		case "sequence":
			query = `SELECT sql FROM duckdb_sequences() WHERE database_name=current_database() AND schema_name=? AND sequence_name=?`
		case "function":
			target := strings.ReplaceAll(qualified("duckdb", schema, name), "'", "''")
			query = `SELECT string_agg('CREATE OR REPLACE MACRO ` + target + `('||array_to_string(parameters,', ')||') AS '||CASE WHEN function_type='table_macro' THEN 'TABLE ' ELSE '' END||macro_definition||';', chr(10)) FROM duckdb_functions() WHERE NOT internal AND database_name=current_database() AND schema_name=? AND function_name=?`
		case "type":
			target := strings.ReplaceAll(qualified("duckdb", schema, name), "'", "''")
			query = `SELECT 'CREATE TYPE ` + target + ` AS ENUM ('||array_to_string(list_transform(labels, lambda x: chr(39)||replace(x,chr(39),chr(39)||chr(39))||chr(39)),', ')||');' FROM duckdb_types() WHERE database_name=current_database() AND schema_name=? AND type_name=? AND labels IS NOT NULL`
		default:
			return "", errors.New("no definition available for " + kind + " objects")
		}
		err := db.QueryRowContext(ctx, query, schema, name).Scan(&statement)
		if errors.Is(err, sql.ErrNoRows) {
			err = errors.New("the database has no definition to show for this object")
		}
		return statement, err
	case "clickhouse":
		if kind == "function" {
			err := db.QueryRowContext(ctx, `SELECT create_query FROM system.functions WHERE origin='SQLUserDefined' AND name=?`, name).Scan(&statement)
			return statement, err
		}
		if kind != "table" && kind != "view" {
			return "", errors.New("DDL is available for tables and views")
		}
		err := db.QueryRowContext(ctx, "SHOW CREATE TABLE "+qualified("clickhouse", schema, name)).Scan(&statement)
		return statement, err
	}
	return "", errors.New("DDL is not supported for this engine")
}
