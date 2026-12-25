package engine

import (
	"context"
	"database/sql"
	"strings"

	_ "modernc.org/sqlite"
)

// loadClickHouseFunctions lists CREATE FUNCTION definitions. They belong to
// the server, not to a database, so every database shows them.
func loadClickHouseFunctions(ctx context.Context, db *sql.DB, database string, result *Schema) error {
	functions, err := queryStrings(ctx, db, `SELECT name FROM system.functions WHERE origin='SQLUserDefined' ORDER BY name`)
	for _, name := range functions {
		result.Routines = append(result.Routines, Routine{Schema: database, Name: name, Kind: "function"})
	}
	return err
}

// loadClickHouseKeys marks primary-key columns (system.columns is exact per
// column) and adds one Index per table for its sorting/primary key, which is
// the closest ClickHouse concept to a traditional index.
func loadClickHouseKeys(ctx context.Context, db *sql.DB, result *Schema) error {
	rows, err := db.QueryContext(ctx, `SELECT database,table,name FROM system.columns WHERE database=currentDatabase() AND is_in_primary_key=1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var schemaName, table, name string
		if err := rows.Scan(&schemaName, &table, &name); err != nil {
			rows.Close()
			return err
		}
		key := tableKey(schemaName, table)
		for i := range result.Tables[key] {
			if result.Tables[key][i].Name == name {
				result.Tables[key][i].PrimaryKey = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	keyRows, err := db.QueryContext(ctx, `SELECT database,name,primary_key FROM system.tables WHERE database=currentDatabase() AND primary_key!=''`)
	if err != nil {
		return err
	}
	defer keyRows.Close()
	for keyRows.Next() {
		var schemaName, table, primaryKey string
		if err := keyRows.Scan(&schemaName, &table, &primaryKey); err != nil {
			return err
		}
		var columns []string
		for _, column := range strings.Split(primaryKey, ",") {
			if column = strings.TrimSpace(column); column != "" {
				columns = append(columns, column)
			}
		}
		if len(columns) == 0 {
			continue
		}
		key := tableKey(schemaName, table)
		result.Indexes[key] = append(result.Indexes[key], Index{Name: "primary key", Columns: columns, Unique: true, Primary: true})
	}
	return keyRows.Err()
}

// loadClickHouseSkippingIndexes adds a table's data skipping indexes (ALTER
// TABLE ... ADD INDEX), which ClickHouse keeps apart from the sorting key.
// The expression stands in the column list, as it does for an expression
// index elsewhere, and the index type is its method.
func loadClickHouseSkippingIndexes(ctx context.Context, db *sql.DB, result *Schema) error {
	rows, err := db.QueryContext(ctx, `SELECT database,table,name,expr,type_full FROM system.data_skipping_indices WHERE database=currentDatabase() ORDER BY database,table,name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var schemaName, table, name, expression, kind string
		if err := rows.Scan(&schemaName, &table, &name, &expression, &kind); err != nil {
			return err
		}
		key := tableKey(schemaName, table)
		result.Indexes[key] = append(result.Indexes[key], Index{Name: name, Columns: []string{expression}, Method: kind})
	}
	return rows.Err()
}
