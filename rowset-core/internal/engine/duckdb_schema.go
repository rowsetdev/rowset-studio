package engine

import (
	"context"
	"database/sql"
	"strings"

	_ "modernc.org/sqlite"
)

// loadDuckDBObjects lists macros (as functions), sequences and types.
func loadDuckDBObjects(ctx context.Context, db *sql.DB, result *Schema) error {
	routines, err := db.QueryContext(ctx, `SELECT DISTINCT schema_name,function_name,array_to_string(parameters,', '),CASE WHEN function_type='table_macro' THEN 1 ELSE 0 END FROM duckdb_functions() WHERE NOT internal AND database_name=current_database() AND function_type IN ('macro','table_macro') ORDER BY 1,2,3`)
	if err != nil {
		return err
	}
	defer routines.Close()
	for routines.Next() {
		item := Routine{Kind: "function"}
		var arguments sql.NullString
		var table int
		if err := routines.Scan(&item.Schema, &item.Name, &arguments, &table); err != nil {
			return err
		}
		item.Arguments, item.Table = arguments.String, table == 1
		result.Routines = append(result.Routines, item)
	}
	if err := routines.Err(); err != nil {
		return err
	}
	objects, err := queryObjects(ctx, db, `SELECT schema_name,'sequence',sequence_name,'' FROM duckdb_sequences() WHERE database_name=current_database()
		UNION ALL SELECT schema_name,'type',type_name,CASE WHEN labels IS NOT NULL THEN 'enum: '||array_to_string(labels,', ') ELSE lower(logical_type) END FROM duckdb_types() WHERE NOT internal AND database_name=current_database()
		ORDER BY 1,2,3`)
	for _, item := range objects {
		if item.Kind == "sequence" {
			result.Sequences = append(result.Sequences, Sequence{Schema: item.Schema, Name: item.Name})
		} else {
			result.Objects = append(result.Objects, item)
		}
	}
	return err
}

// loadDuckDBConstraints fills in primary keys (Column.PrimaryKey) and foreign
// keys (Column.References, as "schema.table.column") from duckdb_constraints().
func loadDuckDBConstraints(ctx context.Context, db *sql.DB, result *Schema) error {
	rows, err := db.QueryContext(ctx, `SELECT schema_name,table_name,constraint_type,constraint_column_names,referenced_table,referenced_column_names FROM duckdb_constraints() WHERE constraint_type IN ('PRIMARY KEY','FOREIGN KEY')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schemaName, table, kind string
		var columnNames, refColumnNames any
		var refTable sql.NullString
		if err := rows.Scan(&schemaName, &table, &kind, &columnNames, &refTable, &refColumnNames); err != nil {
			return err
		}
		columns := duckDBStringList(columnNames)
		key := tableKey(schemaName, table)
		if kind == "PRIMARY KEY" {
			for _, name := range columns {
				for i := range result.Tables[key] {
					if result.Tables[key][i].Name == name {
						result.Tables[key][i].PrimaryKey = true
					}
				}
			}
			continue
		}
		if !refTable.Valid {
			continue
		}
		refColumns := duckDBStringList(refColumnNames)
		for i, name := range columns {
			refColumn := ""
			if i < len(refColumns) {
				refColumn = refColumns[i]
			}
			for j := range result.Tables[key] {
				if result.Tables[key][j].Name == name {
					result.Tables[key][j].References = schemaName + "." + refTable.String + "." + refColumn
				}
			}
		}
	}
	return rows.Err()
}

// loadDuckDBIndexes fills in result.Indexes from duckdb_indexes(). expressions
// comes back as a formatted string like "[col1, col2]" or "['quoted col']"
// rather than a scannable list, so it's parsed with duckDBExpressionList.
func loadDuckDBIndexes(ctx context.Context, db *sql.DB, result *Schema) error {
	rows, err := db.QueryContext(ctx, `SELECT schema_name,table_name,index_name,is_unique,is_primary,expressions FROM duckdb_indexes()`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schemaName, table, name, expressions string
		var unique, primary bool
		if err := rows.Scan(&schemaName, &table, &name, &unique, &primary, &expressions); err != nil {
			return err
		}
		key := tableKey(schemaName, table)
		result.Indexes[key] = append(result.Indexes[key], Index{Name: name, Columns: duckDBExpressionList(expressions), Unique: unique, Primary: primary})
	}
	return rows.Err()
}

// duckDBStringList reads a duckdb_constraints() LIST(VARCHAR) column, which
// the driver scans as []any of strings.
func duckDBStringList(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	result := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := item.(string); ok {
			result = append(result, s)
		}
	}
	return result
}

// duckDBExpressionList parses duckdb_indexes().expressions, a string shaped
// like a list literal - "[col1, col2]", with identifiers that need quoting
// wrapped in their own quotes, e.g. "['\"my col\"']".
func duckDBExpressionList(expressions string) []string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(expressions), "["), "]")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, ", ")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.Trim(strings.TrimSpace(part), "'")
		part = strings.Trim(part, `"`)
		result = append(result, part)
	}
	return result
}
