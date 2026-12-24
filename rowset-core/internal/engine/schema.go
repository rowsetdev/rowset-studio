package engine

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"
)

func tableKey(schema, table string) string {
	if schema == "" {
		return table
	}
	return schema + "." + table
}

func (m *Manager) Databases(ctx context.Context, connection Connection) ([]string, error) {
	if FileEngine(connection.Engine) {
		return []string{connection.Database}, nil
	}
	if connection.Engine == "mongodb" {
		return mongoDatabases(ctx, connection)
	}
	if connection.Engine == "redis" || connection.Engine == "valkey" {
		return redisDatabases(ctx, connection)
	}
	if connection.Engine == "cassandra" {
		return cassandraDatabases(ctx, connection)
	}
	if connection.Engine == "elasticsearch" {
		return elasticsearchDatabases(ctx, connection)
	}
	db, err := m.database(connection)
	if err != nil {
		return nil, err
	}
	query := ""
	switch strings.ToLower(connection.Engine) {
	case "clickhouse":
		// INFORMATION_SCHEMA is a case-variant alias ClickHouse keeps for MySQL
		// compatibility; information_schema is the canonical one, so only that
		// one is listed to avoid showing the same schema twice.
		query = "SELECT name FROM system.databases WHERE name != 'INFORMATION_SCHEMA' ORDER BY name"
	case "postgres", "postgresql", "cockroachdb":
		query = "SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname"
	case "mysql", "mariadb":
		query = "SELECT CAST(schema_name AS CHAR) FROM information_schema.schemata ORDER BY schema_name"
	case "mssql", "sqlserver":
		query = "SELECT name FROM sys.databases WHERE state_desc='ONLINE' ORDER BY name"
	default:
		return nil, fmt.Errorf("unsupported engine: %s", connection.Engine)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if name != "" {
			result = append(result, name)
		}
	}
	return result, rows.Err()
}

func (m *Manager) Schema(ctx context.Context, connection Connection) (Schema, error) {
	if connection.Engine == "mongodb" {
		schema, err := mongoSchema(ctx, connection)
		return schema, plainServerHint(connection, err)
	}
	if connection.Engine == "redis" || connection.Engine == "valkey" {
		return redisSchema(ctx, connection)
	}
	if connection.Engine == "cassandra" {
		return cassandraSchema(ctx, connection)
	}
	if connection.Engine == "elasticsearch" {
		schema, err := elasticsearchSchema(ctx, connection)
		return schema, plainServerHint(connection, err)
	}
	db, err := m.database(connection)
	if err != nil {
		return Schema{}, err
	}
	if AdditionalEngine(connection.Engine) {
		return additionalSchema(ctx, db, connection)
	}
	result := Schema{Tables: map[string][]Column{}, Indexes: map[string][]Index{}, Views: map[string]bool{}}
	engine := strings.ToLower(connection.Engine)
	if engine == "cockroachdb" {
		// CockroachDB emulates PostgreSQL's wire protocol and system catalogs
		// closely enough that the same catalog queries work unmodified.
		engine = "postgres"
	}
	query, err := schemaColumnsQuery(engine)
	if err != nil {
		return result, err
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var schemaName, table, name, dataType, nullable string
		var defaultValue, generated, comment sql.NullString
		if err := rows.Scan(&schemaName, &table, &name, &dataType, &nullable, &defaultValue, &generated, &comment); err != nil {
			rows.Close()
			return result, err
		}
		key := tableKey(schemaName, table)
		result.Tables[key] = append(result.Tables[key], Column{Schema: schemaName, Table: table, Name: name, DataType: dataType, Nullable: strings.EqualFold(nullable, "YES"), Default: defaultValue.String, Generated: generated.String, Comment: comment.String})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	if err := rows.Close(); err != nil {
		return result, err
	}
	// Tables and columns are the explorer's core payload. Load optional object
	// metadata concurrently and cap the whole enrichment phase: a database user
	// may have SELECT without VIEW DEFINITION, and one slow/denied object kind
	// must not hide every table in a large database.
	enrichmentCtx, cancelEnrichment := context.WithTimeout(ctx, 15*time.Second)
	defer cancelEnrichment()
	enrichments := loadSchemaEnrichments(enrichmentCtx, db, engine, connection.Engine != "cockroachdb")
	// One read per loader in loadSchemaEnrichments: primary keys, foreign
	// keys, indexes, views, routines, triggers, sequences and other objects.
	for range 8 {
		enrichment := <-enrichments
		if enrichment.err != nil {
			result.Warnings = append(result.Warnings, metadataWarning(enrichment.name, enrichment.err))
			continue
		}
		switch enrichment.name {
		case "primary keys":
			applyPrimaryKeys(&result, enrichment.primaryKeys)
		case "foreign keys":
			applyForeignKeys(&result, enrichment.foreignKeys)
		case "indexes":
			result.Indexes = enrichment.indexes
		case "views":
			result.Views, result.Materialized = enrichment.views, enrichment.materialized
		case "routines":
			result.Routines = enrichment.routines
		case "triggers":
			result.Triggers = enrichment.triggers
		case "sequences":
			result.Sequences = enrichment.sequences
			if engine == "mariadb" {
				// MariaDB lists a sequence among its tables as well.
				for _, item := range result.Sequences {
					delete(result.Tables, tableKey(item.Schema, item.Name))
				}
			}
		case "types":
			result.Objects = enrichment.objects
		}
	}
	return result, nil
}

// CockroachDB answers the PostgreSQL catalogue queries, and adds two system
// schemas of its own. Left in, crdb_internal alone buries a user's tables
// under a hundred others in the explorer, the console's \dt and completion.
// The names are Cockroach's, so naming them costs PostgreSQL nothing.

func schemaColumnsQuery(engine string) (string, error) {
	query := `SELECT table_schema,table_name,column_name,data_type,is_nullable FROM information_schema.columns`
	orderBy := " ORDER BY table_schema,table_name,ordinal_position"
	switch engine {
	case "postgres":
		// PostgreSQL's information_schema.columns leaves materialized views
		// out (CockroachDB's lists them), so the columns of one it left out
		// come from pg_attribute and join the rest by position.
		query = `SELECT table_schema,table_name,column_name,data_type,is_nullable,column_default,generated,comment FROM (
		SELECT cols.table_schema,cols.table_name,cols.column_name,pg_catalog.format_type(a.atttypid,a.atttypmod) AS data_type,cols.is_nullable::text AS is_nullable,cols.column_default::text AS column_default,CASE WHEN cols.is_identity='YES' THEN 'identity '||cols.identity_generation WHEN cols.is_generated='ALWAYS' THEN 'generated: '||COALESCE(cols.generation_expression,'') ELSE '' END AS generated,pg_catalog.col_description(c.oid,a.attnum) AS comment,cols.ordinal_position::int AS position
		FROM information_schema.columns cols
		JOIN pg_catalog.pg_namespace n ON n.nspname=cols.table_schema
		JOIN pg_catalog.pg_class c ON c.relnamespace=n.oid AND c.relname=cols.table_name
		JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attname=cols.column_name
		WHERE cols.table_schema NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')
		UNION ALL
		SELECT n.nspname::text,c.relname::text,a.attname::text,pg_catalog.format_type(a.atttypid,a.atttypmod),CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END,NULL,'',pg_catalog.col_description(c.oid,a.attnum),a.attnum::int
		FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
		JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
		WHERE c.relkind='m' AND n.nspname NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')
		AND NOT EXISTS (SELECT 1 FROM information_schema.columns listed WHERE listed.table_schema=n.nspname AND listed.table_name=c.relname)
		) columns_and_matviews`
		orderBy = " ORDER BY table_schema,table_name,position"
	case "mysql", "mariadb":
		query = `SELECT CAST(table_schema AS CHAR),CAST(table_name AS CHAR),CAST(column_name AS CHAR),CAST(column_type AS CHAR),CAST(is_nullable AS CHAR),CAST(column_default AS CHAR),CAST(extra AS CHAR),CAST(column_comment AS CHAR) FROM information_schema.columns WHERE table_schema=DATABASE()`
	case "mssql", "sqlserver":
		// INFORMATION_SCHEMA object-name resolution can follow a database's
		// catalog collation. Use SQL Server's native catalogs so metadata
		// discovery works consistently across case-sensitive/custom catalogs.
		query = `SELECT s.name,o.name,c.name,ty.name + CASE
			WHEN ty.name IN ('varchar','nvarchar','varbinary','char','nchar','binary') THEN '('+CASE WHEN c.max_length=-1 THEN 'max' ELSE CAST(CASE WHEN ty.name IN ('nvarchar','nchar') THEN c.max_length/2 ELSE c.max_length END AS varchar(10)) END+')'
			WHEN ty.name IN ('decimal','numeric') THEN '('+CAST(c.precision AS varchar(10))+','+CAST(c.scale AS varchar(10))+')'
			WHEN ty.name IN ('datetime2','datetimeoffset','time') THEN '('+CAST(c.scale AS varchar(10))+')' ELSE '' END,
			CASE WHEN c.is_nullable=1 THEN 'YES' ELSE 'NO' END,dc.definition,
			CASE WHEN c.is_identity=1 THEN 'identity' WHEN c.is_computed=1 THEN 'computed: '+COALESCE(cc.definition,'') ELSE '' END,CAST(ep.value AS nvarchar(4000))
			FROM sys.objects o
			JOIN sys.schemas s ON s.schema_id=o.schema_id
			JOIN sys.columns c ON c.object_id=o.object_id
			JOIN sys.types ty ON ty.user_type_id=c.user_type_id
			LEFT JOIN sys.default_constraints dc ON dc.object_id=c.default_object_id
			LEFT JOIN sys.computed_columns cc ON cc.object_id=c.object_id AND cc.column_id=c.column_id
			LEFT JOIN sys.extended_properties ep ON ep.class=1 AND ep.major_id=c.object_id AND ep.minor_id=c.column_id AND ep.name='MS_Description'
			WHERE o.type IN ('U','V') AND o.is_ms_shipped=0`
		orderBy = " ORDER BY s.name,o.name,c.column_id"
	default:
		return "", fmt.Errorf("unsupported engine: %s", engine)
	}
	query += orderBy
	return query, nil
}

type schemaEnrichment struct {
	name         string
	primaryKeys  map[string]bool
	foreignKeys  map[string]string
	indexes      map[string][]Index
	views        map[string]bool
	materialized map[string]bool
	objects      []Object
	routines     []Routine
	triggers     []Trigger
	sequences    []Sequence
	err          error
}

func loadSchemaEnrichments(ctx context.Context, db *sql.DB, engine string, postgresDetails bool) <-chan schemaEnrichment {
	output := make(chan schemaEnrichment, 8)
	// At most two catalog reads run together, so a slow object kind does not
	// consume the entire deadline while small database pools remain usable.
	limit := make(chan struct{}, 2)
	loaders := []func() schemaEnrichment{
		func() schemaEnrichment {
			items, err := loadPrimaryKeys(ctx, db, engine)
			return schemaEnrichment{name: "primary keys", primaryKeys: items, err: err}
		},
		func() schemaEnrichment {
			items, err := loadForeignKeys(ctx, db, engine)
			return schemaEnrichment{name: "foreign keys", foreignKeys: items, err: err}
		},
		func() schemaEnrichment {
			value := Schema{Indexes: map[string][]Index{}}
			err := loadIndexes(ctx, db, engine, &value, postgresDetails)
			return schemaEnrichment{name: "indexes", indexes: value.Indexes, err: err}
		},
		func() schemaEnrichment {
			value := Schema{Views: map[string]bool{}, Materialized: map[string]bool{}}
			err := loadViews(ctx, db, engine, &value)
			return schemaEnrichment{name: "views", views: value.Views, materialized: value.Materialized, err: err}
		},
		func() schemaEnrichment {
			value := Schema{}
			err := loadRoutines(ctx, db, engine, &value, postgresDetails)
			return schemaEnrichment{name: "routines", routines: value.Routines, err: err}
		},
		func() schemaEnrichment {
			value := Schema{}
			err := loadTriggers(ctx, db, engine, &value)
			return schemaEnrichment{name: "triggers", triggers: value.Triggers, err: err}
		},
		func() schemaEnrichment {
			value := Schema{}
			err := loadSequences(ctx, db, engine, &value)
			return schemaEnrichment{name: "sequences", sequences: value.Sequences, err: err}
		},
		func() schemaEnrichment {
			items, err := loadObjects(ctx, db, engine, postgresDetails)
			return schemaEnrichment{name: "types", objects: items, err: err}
		},
	}
	names := []string{"primary keys", "foreign keys", "indexes", "views", "routines", "triggers", "sequences", "types"}
	for index, loader := range loaders {
		go func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			// A driver panic in one optional catalog read becomes that
			// object kind's warning instead of stopping Rowset.
			defer func() {
				if recovered := recover(); recovered != nil {
					slog.Error("schema metadata read panicked", "kind", names[index], "panic", recovered, "stack", string(debug.Stack()))
					output <- schemaEnrichment{name: names[index], err: fmt.Errorf("internal error: %v", recovered)}
				}
			}()
			output <- loader()
		}()
	}
	return output
}

func applyPrimaryKeys(schema *Schema, keys map[string]bool) {
	for tableKey, columns := range schema.Tables {
		for index := range columns {
			coord := tableKey + "." + columns[index].Name
			columns[index].PrimaryKey = keys[coord]
		}
		schema.Tables[tableKey] = columns
	}
}

func applyForeignKeys(schema *Schema, keys map[string]string) {
	for tableKey, columns := range schema.Tables {
		for index := range columns {
			coord := tableKey + "." + columns[index].Name
			columns[index].References = keys[coord]
		}
		schema.Tables[tableKey] = columns
	}
}

func metadataWarning(kind string, err error) string {
	return fmt.Sprintf("%s metadata unavailable: %v", kind, err)
}

func loadPrimaryKeys(ctx context.Context, db *sql.DB, engine string) (map[string]bool, error) {
	query := `SELECT tc.table_schema,tc.table_name,kcu.column_name FROM information_schema.table_constraints tc JOIN information_schema.key_column_usage kcu ON kcu.constraint_name=tc.constraint_name AND kcu.table_schema=tc.table_schema AND kcu.table_name=tc.table_name WHERE tc.constraint_type='PRIMARY KEY'`
	if engine == "postgres" {
		query += " AND tc.table_schema NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')"
	}
	if engine == "mysql" || engine == "mariadb" {
		query += " AND tc.table_schema=DATABASE()"
	}
	if engine == "mssql" || engine == "sqlserver" {
		query = `SELECT s.name,t.name,c.name
			FROM sys.indexes i
			JOIN sys.tables t ON t.object_id=i.object_id
			JOIN sys.schemas s ON s.schema_id=t.schema_id
			JOIN sys.index_columns ic ON ic.object_id=i.object_id AND ic.index_id=i.index_id
			JOIN sys.columns c ON c.object_id=ic.object_id AND c.column_id=ic.column_id
			WHERE i.is_primary_key=1`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var schema, table, column string
		if err := rows.Scan(&schema, &table, &column); err != nil {
			return nil, err
		}
		result[tableKey(schema, table)+"."+column] = true
	}
	return result, rows.Err()
}

func loadForeignKeys(ctx context.Context, db *sql.DB, engine string) (map[string]string, error) {
	var query string
	switch engine {
	case "postgres":
		query = `SELECT n.nspname,c.relname,a.attname,rn.nspname,rc.relname,ra.attname
		FROM pg_constraint fk JOIN pg_class c ON c.oid=fk.conrelid JOIN pg_namespace n ON n.oid=c.relnamespace
		JOIN pg_class rc ON rc.oid=fk.confrelid JOIN pg_namespace rn ON rn.oid=rc.relnamespace
		CROSS JOIN LATERAL unnest(fk.conkey,fk.confkey) AS pair(local_column,remote_column)
		JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=pair.local_column
		JOIN pg_attribute ra ON ra.attrelid=rc.oid AND ra.attnum=pair.remote_column
		WHERE fk.contype='f' AND n.nspname NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')`
	case "mysql", "mariadb":
		query = `SELECT CAST(table_schema AS CHAR),CAST(table_name AS CHAR),CAST(column_name AS CHAR),CAST(referenced_table_schema AS CHAR),CAST(referenced_table_name AS CHAR),CAST(referenced_column_name AS CHAR) FROM information_schema.key_column_usage WHERE table_schema=DATABASE() AND referenced_table_name IS NOT NULL`
	case "mssql", "sqlserver":
		query = `SELECT s.name,t.name,c.name,rs.name,rt.name,rc.name FROM sys.foreign_key_columns fkc JOIN sys.tables t ON t.object_id=fkc.parent_object_id JOIN sys.schemas s ON s.schema_id=t.schema_id JOIN sys.columns c ON c.object_id=fkc.parent_object_id AND c.column_id=fkc.parent_column_id JOIN sys.tables rt ON rt.object_id=fkc.referenced_object_id JOIN sys.schemas rs ON rs.schema_id=rt.schema_id JOIN sys.columns rc ON rc.object_id=fkc.referenced_object_id AND rc.column_id=fkc.referenced_column_id`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var schema, table, column, refSchema, refTable, refColumn string
		if err := rows.Scan(&schema, &table, &column, &refSchema, &refTable, &refColumn); err != nil {
			return nil, err
		}
		result[tableKey(schema, table)+"."+column] = refSchema + "." + refTable + "." + refColumn
	}
	return result, rows.Err()
}

func loadIndexes(ctx context.Context, db *sql.DB, engine string, schema *Schema, postgresDetails bool) error {
	var query string
	switch engine {
	case "postgres":
		details := ""
		definition := "pg_get_indexdef(ix.indexrelid,pos.ordinality::int,true)"
		if postgresDetails {
			details = ",(pos.ordinality > COALESCE((to_jsonb(ix)->>'indnkeyatts')::int,ix.indnatts)),pg_get_expr(ix.indpred,ix.indrelid),(SELECT CASE WHEN am.amname='btree' THEN '' ELSE am.amname::text END FROM pg_am am WHERE am.oid=i.relam)"
			definition += ` || CASE WHEN pg_index_column_has_property(ix.indexrelid,pos.ordinality::int,'desc') THEN ' DESC' ELSE '' END
			|| CASE WHEN pg_index_column_has_property(ix.indexrelid,pos.ordinality::int,'nulls_first') AND NOT pg_index_column_has_property(ix.indexrelid,pos.ordinality::int,'desc') THEN ' NULLS FIRST'
			WHEN NOT pg_index_column_has_property(ix.indexrelid,pos.ordinality::int,'nulls_first') AND pg_index_column_has_property(ix.indexrelid,pos.ordinality::int,'desc') THEN ' NULLS LAST' ELSE '' END`
		}
		query = `SELECT n.nspname,t.relname,i.relname,ix.indisunique,ix.indisprimary,` + definition + details + `
		FROM pg_index ix JOIN pg_class t ON t.oid=ix.indrelid JOIN pg_class i ON i.oid=ix.indexrelid JOIN pg_namespace n ON n.oid=t.relnamespace
		CROSS JOIN LATERAL unnest(ix.indkey) WITH ORDINALITY AS pos(attnum,ordinality)
		WHERE n.nspname NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension') ORDER BY n.nspname,t.relname,i.relname,pos.ordinality`
	case "mysql", "mariadb":
		query = `SELECT CAST(table_schema AS CHAR),CAST(table_name AS CHAR),CAST(index_name AS CHAR),(non_unique=0),(index_name='PRIMARY'),CAST(CONCAT(column_name,CASE WHEN sub_part IS NOT NULL THEN CONCAT('(',sub_part,')') ELSE '' END,CASE WHEN collation='D' THEN ' DESC' ELSE '' END) AS CHAR) FROM information_schema.statistics WHERE table_schema=DATABASE() ORDER BY table_schema,table_name,index_name,seq_in_index`
	case "mssql", "sqlserver":
		query = `SELECT s.name,t.name,i.name,i.is_unique,i.is_primary_key,c.name + CASE WHEN ic.is_descending_key=1 AND ic.is_included_column=0 THEN ' DESC' ELSE '' END,ic.is_included_column,i.filter_definition FROM sys.indexes i JOIN sys.tables t ON t.object_id=i.object_id JOIN sys.schemas s ON s.schema_id=t.schema_id JOIN sys.index_columns ic ON ic.object_id=i.object_id AND ic.index_id=i.index_id JOIN sys.columns c ON c.object_id=ic.object_id AND c.column_id=ic.column_id WHERE i.name IS NOT NULL ORDER BY s.name,t.name,i.name,ic.is_included_column,ic.key_ordinal,ic.index_column_id`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schemaName, table, name string
		var columnValue sql.NullString
		var unique, primary bool
		var included bool
		var filter sql.NullString
		var method sql.NullString
		var err error
		if engine == "postgres" && postgresDetails {
			err = rows.Scan(&schemaName, &table, &name, &unique, &primary, &columnValue, &included, &filter, &method)
		} else if engine == "mssql" || engine == "sqlserver" {
			err = rows.Scan(&schemaName, &table, &name, &unique, &primary, &columnValue, &included, &filter)
		} else {
			err = rows.Scan(&schemaName, &table, &name, &unique, &primary, &columnValue)
		}
		if err != nil {
			return err
		}
		column := columnValue.String
		if !columnValue.Valid {
			column = "<expression; see DDL>"
		}
		key := tableKey(schemaName, table)
		found := false
		for index := range schema.Indexes[key] {
			if schema.Indexes[key][index].Name == name {
				if included {
					schema.Indexes[key][index].IncludedColumns = append(schema.Indexes[key][index].IncludedColumns, column)
				} else {
					schema.Indexes[key][index].Columns = append(schema.Indexes[key][index].Columns, column)
				}
				found = true
				break
			}
		}
		if !found {
			item := Index{Name: name, Unique: unique, Primary: primary, Filter: filter.String, Method: method.String}
			if included {
				item.IncludedColumns = []string{column}
			} else {
				item.Columns = []string{column}
			}
			schema.Indexes[key] = append(schema.Indexes[key], item)
		}
	}
	return rows.Err()
}

func loadViews(ctx context.Context, db *sql.DB, engine string, schema *Schema) error {
	query := "SELECT table_schema,table_name,0 FROM information_schema.views"
	if engine == "postgres" {
		query += " WHERE table_schema NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension') UNION ALL SELECT schemaname,matviewname,1 FROM pg_matviews"
	} else if engine == "mysql" || engine == "mariadb" {
		query += " WHERE table_schema=DATABASE()"
	} else if engine == "mssql" || engine == "sqlserver" {
		query = "SELECT s.name,v.name,0 FROM sys.views v JOIN sys.schemas s ON s.schema_id=v.schema_id WHERE v.is_ms_shipped=0"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var owner, name string
		var materialized int
		if err := rows.Scan(&owner, &name, &materialized); err != nil {
			return err
		}
		schema.Views[tableKey(owner, name)] = true
		if materialized == 1 {
			schema.Materialized[tableKey(owner, name)] = true
		}
	}
	return rows.Err()
}

// loadSequences lists sequence objects. MySQL has none.
func loadSequences(ctx context.Context, db *sql.DB, engine string, schema *Schema) error {
	var query string
	switch engine {
	case "postgres":
		query = "SELECT sequence_schema,sequence_name FROM information_schema.sequences WHERE sequence_schema NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')"
	case "mariadb":
		query = "SELECT table_schema,table_name FROM information_schema.tables WHERE table_type='SEQUENCE' AND table_schema=DATABASE()"
	case "mssql", "sqlserver":
		query = "SELECT s.name,q.name FROM sys.sequences q JOIN sys.schemas s ON s.schema_id=q.schema_id"
	default:
		return nil
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item Sequence
		if err := rows.Scan(&item.Schema, &item.Name); err != nil {
			return err
		}
		schema.Sequences = append(schema.Sequences, item)
	}
	return rows.Err()
}

func loadRoutines(ctx context.Context, db *sql.DB, engine string, schema *Schema, postgresDetails bool) error {
	var query string
	switch {
	case engine == "mssql" || engine == "sqlserver":
		query = `SELECT s.name,o.name,CASE WHEN RTRIM(o.type)='P' THEN 'procedure' ELSE 'function' END,'',CASE WHEN o.type IN ('IF','TF') THEN 1 ELSE 0 END FROM sys.objects o JOIN sys.schemas s ON s.schema_id=o.schema_id WHERE o.type IN ('P','FN','IF','TF') AND o.is_ms_shipped=0 ORDER BY s.name,o.name`
	case engine == "postgres" && postgresDetails:
		// Functions an extension installed (pgcrypto's forty) belong to the
		// extension; pgAdmin leaves them out of a schema too. Aggregates have
		// no definition to show. prokind is read through JSON because
		// PostgreSQL 10 does not have it.
		query = `SELECT n.nspname::text,p.proname::text,CASE WHEN to_jsonb(p)->>'prokind'='p' THEN 'procedure' ELSE 'function' END,pg_catalog.pg_get_function_identity_arguments(p.oid),CASE WHEN p.proretset THEN 1 ELSE 0 END
		FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
		WHERE n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg\_%' AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_aggregate ag WHERE ag.aggfnoid=p.oid)
		AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid='pg_catalog.pg_proc'::regclass AND d.objid=p.oid AND d.deptype='e')
		ORDER BY 1,2,4`
	case engine == "postgres":
		query = `SELECT routine_schema,routine_name,LOWER(routine_type),'',0 FROM information_schema.routines
		WHERE routine_type IS NOT NULL AND routine_schema NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension') ORDER BY routine_schema,routine_name`
	default:
		query = "SELECT routine_schema,routine_name,LOWER(routine_type),'',0 FROM information_schema.routines WHERE routine_schema=DATABASE() ORDER BY routine_schema,routine_name"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item Routine
		var table int
		if err := rows.Scan(&item.Schema, &item.Name, &item.Kind, &item.Arguments, &table); err != nil {
			return err
		}
		item.Table = table == 1
		schema.Routines = append(schema.Routines, item)
	}
	if err := rows.Err(); err != nil || engine == "postgres" {
		return err
	}
	rows.Close()
	// A routine without its parameter list is still worth listing.
	if err := loadParameters(ctx, db, engine, schema); err != nil {
		slog.Warn("routine parameters are not available", "engine", engine, "error", err)
	}
	if engine != "mysql" && engine != "mariadb" {
		return nil
	}
	return loadEvents(ctx, db, schema)
}

// loadParameters fills Routine.Arguments where the catalog lists parameters
// one per row.
func loadParameters(ctx context.Context, db *sql.DB, engine string, schema *Schema) error {
	query := `SELECT CAST(specific_schema AS CHAR),CAST(specific_name AS CHAR),CAST(LOWER(routine_type) AS CHAR),CAST(CONCAT(CASE WHEN parameter_mode IN ('OUT','INOUT') THEN CONCAT(parameter_mode,' ') ELSE '' END,parameter_name,' ',dtd_identifier) AS CHAR) FROM information_schema.parameters WHERE specific_schema=DATABASE() AND ordinal_position>0 ORDER BY specific_name,routine_type,ordinal_position`
	if engine == "mssql" || engine == "sqlserver" {
		query = `SELECT s.name,o.name,CASE WHEN RTRIM(o.type)='P' THEN 'procedure' ELSE 'function' END,p.name+' '+ty.name+CASE WHEN p.is_output=1 THEN ' OUTPUT' ELSE '' END FROM sys.parameters p JOIN sys.objects o ON o.object_id=p.object_id JOIN sys.schemas s ON s.schema_id=o.schema_id JOIN sys.types ty ON ty.user_type_id=p.user_type_id WHERE o.type IN ('P','FN','IF','TF') AND p.parameter_id>0 ORDER BY s.name,o.name,p.parameter_id`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	arguments := map[[3]string][]string{}
	for rows.Next() {
		var key [3]string
		var argument sql.NullString
		if err := rows.Scan(&key[0], &key[1], &key[2], &argument); err != nil {
			return err
		}
		arguments[key] = append(arguments[key], argument.String)
	}
	for index := range schema.Routines {
		item := &schema.Routines[index]
		item.Arguments = strings.Join(arguments[[3]string{item.Schema, item.Name, item.Kind}], ", ")
	}
	return rows.Err()
}

// loadObjects lists user-defined types, PostgreSQL extensions and SQL Server
// synonyms. MySQL and MariaDB have none of them.
func loadObjects(ctx context.Context, db *sql.DB, engine string, postgresDetails bool) ([]Object, error) {
	var query string
	switch {
	case engine == "postgres":
		enums := `SELECT n.nspname::text,'type',t.typname::text,'enum: '||(SELECT string_agg(e.enumlabel::text,', ' ORDER BY e.enumsortorder) FROM pg_catalog.pg_enum e WHERE e.enumtypid=t.oid)
		FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace WHERE t.typtype='e' AND n.nspname NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')`
		if !postgresDetails {
			query = enums
			break
		}
		member := ` AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid='pg_catalog.pg_type'::regclass AND d.objid=t.oid AND d.deptype='e')`
		query = enums + member + `
		UNION ALL SELECT n.nspname::text,'type',t.typname::text,CASE WHEN t.typtype='d' THEN 'domain: '||pg_catalog.format_type(t.typbasetype,t.typtypmod) ELSE 'composite' END
		FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace LEFT JOIN pg_catalog.pg_class c ON c.oid=t.typrelid
		WHERE (t.typtype='d' OR t.typtype='c' AND c.relkind='c') AND n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg\_%'` + member + `
		UNION ALL SELECT n.nspname::text,'extension',x.extname::text,x.extversion FROM pg_catalog.pg_extension x JOIN pg_catalog.pg_namespace n ON n.oid=x.extnamespace WHERE x.extname<>'plpgsql'
		ORDER BY 1,2,3`
	case engine == "mssql" || engine == "sqlserver":
		query = `SELECT s.name,'synonym',y.name,'for '+y.base_object_name FROM sys.synonyms y JOIN sys.schemas s ON s.schema_id=y.schema_id
		UNION ALL SELECT s.name,'type',t.name,CASE WHEN t.is_table_type=1 THEN 'table type' ELSE COALESCE(b.name,'') END FROM sys.types t JOIN sys.schemas s ON s.schema_id=t.schema_id LEFT JOIN sys.types b ON b.user_type_id=t.system_type_id WHERE t.is_user_defined=1
		ORDER BY 1,2,3`
	default:
		return nil, nil
	}
	return queryObjects(ctx, db, query)
}

func queryObjects(ctx context.Context, db *sql.DB, query string) ([]Object, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Object
	for rows.Next() {
		var item Object
		var detail sql.NullString
		if err := rows.Scan(&item.Schema, &item.Kind, &item.Name, &detail); err != nil {
			return nil, err
		}
		item.Detail = detail.String
		result = append(result, item)
	}
	return result, rows.Err()
}

// loadEvents lists MySQL and MariaDB scheduled events as routines of kind
// "event", the way Workbench and DBeaver list them beside procedures. A user
// without the EVENT privilege sees none, which is not an error.
func loadEvents(ctx context.Context, db *sql.DB, schema *Schema) error {
	rows, err := db.QueryContext(ctx, "SELECT CAST(event_schema AS CHAR),CAST(event_name AS CHAR) FROM information_schema.events WHERE event_schema=DATABASE() ORDER BY event_name")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		item := Routine{Kind: "event"}
		if err := rows.Scan(&item.Schema, &item.Name); err != nil {
			return err
		}
		schema.Routines = append(schema.Routines, item)
	}
	return rows.Err()
}

func loadTriggers(ctx context.Context, db *sql.DB, engine string, schema *Schema) error {
	var query string
	if engine == "mssql" || engine == "sqlserver" {
		query = `SELECT s.name,tr.name,t.name,CASE WHEN tr.is_instead_of_trigger=1 THEN 'INSTEAD OF' ELSE 'AFTER' END,te.type_desc FROM sys.triggers tr JOIN sys.objects t ON t.object_id=tr.parent_id JOIN sys.schemas s ON s.schema_id=t.schema_id JOIN sys.trigger_events te ON te.object_id=tr.object_id ORDER BY s.name,t.name,tr.name`
	} else {
		query = "SELECT trigger_schema,trigger_name,event_object_table,action_timing,event_manipulation FROM information_schema.triggers"
		if engine == "postgres" {
			query += " WHERE trigger_schema NOT IN ('pg_catalog','information_schema','crdb_internal','pg_extension')"
		} else {
			query += " WHERE trigger_schema=DATABASE()"
		}
		query += " ORDER BY trigger_schema,event_object_table,trigger_name"
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item Trigger
		if err := rows.Scan(&item.Schema, &item.Name, &item.Table, &item.Timing, &item.Event); err != nil {
			return err
		}
		merged := false
		for index := range schema.Triggers {
			existing := &schema.Triggers[index]
			if existing.Schema == item.Schema && existing.Name == item.Name && existing.Table == item.Table {
				if !strings.Contains(existing.Event, item.Event) {
					existing.Event += ", " + item.Event
				}
				merged = true
				break
			}
		}
		if !merged {
			schema.Triggers = append(schema.Triggers, item)
		}
	}
	return rows.Err()
}
