package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type SchemaColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Primary  bool   `json:"primary,omitempty"`
	Default  string `json:"default,omitempty"`
}
type SchemaScriptInput struct {
	Operation string         `json:"operation"`
	Schema    string         `json:"schema"`
	Table     string         `json:"table"`
	Name      string         `json:"name,omitempty"`
	NewName   string         `json:"newName,omitempty"`
	Columns   []SchemaColumn `json:"columns,omitempty"`
}

var schemaTypePattern = regexp.MustCompile(`^(VARCHAR|DECIMAL)(?:\(([0-9]+)(?:,\s*([0-9]+))?\))?$`)
var schemaDefaultPattern = regexp.MustCompile(`^(?:NULL|TRUE|FALSE|CURRENT_TIMESTAMP|CURRENT_DATE|[-+]?[0-9]+(?:\.[0-9]+)?|'(?:[^'\\]|'')*')$`)

// SchemaScript prepares one explicit DDL statement. It never opens a database
// or executes SQL; Studio opens the engine-specific script for review.
func SchemaScript(engineName string, in SchemaScriptInput) (string, error) {
	if !EngineCapabilities(engineName).SchemaScripts {
		return "", fmt.Errorf("table management scripts are unavailable for %s", engineName)
	}
	validName := func(name string) bool {
		return strings.TrimSpace(name) != "" && len(name) <= 128 && !strings.ContainsFunc(name, unicode.IsControl)
	}
	if !validName(in.Table) || in.Schema != "" && !validName(in.Schema) {
		return "", fmt.Errorf("table and schema names must be nonempty identifiers of at most 128 bytes")
	}
	quote := func(name string) string { return QuoteIdentifier(engineName, name) }
	target := quote(in.Table)
	if in.Schema != "" && in.Schema != "default" {
		target = quote(in.Schema) + "." + target
	}
	columnSQL := func(column SchemaColumn) (string, error) {
		if !validName(column.Name) {
			return "", fmt.Errorf("a valid column name is required")
		}
		typ, err := schemaColumnType(engineName, column.Type)
		if err != nil {
			return "", err
		}
		sql := quote(column.Name) + " " + typ
		if !column.Nullable || column.Primary {
			sql += " NOT NULL"
		}
		if column.Default != "" {
			value := strings.TrimSpace(column.Default)
			if !strings.HasPrefix(value, "'") {
				value = strings.ToUpper(value)
			}
			if !schemaDefaultPattern.MatchString(value) {
				return "", fmt.Errorf("default must be a SQL string, number, NULL, TRUE/FALSE, CURRENT_DATE or CURRENT_TIMESTAMP")
			}
			if engineName == "mssql" || engineName == "sqlserver" {
				if value == "TRUE" {
					value = "1"
				}
				if value == "FALSE" {
					value = "0"
				}
				if value == "CURRENT_DATE" {
					value = "CAST(CURRENT_TIMESTAMP AS DATE)"
				}
				if strings.HasPrefix(value, "'") {
					value = "N" + value
				}
			}
			if engineName == "mysql" || engineName == "mariadb" {
				if value == "CURRENT_DATE" || (typ == "TEXT" || typ == "BLOB" || typ == "JSON") && value != "NULL" {
					value = "(" + value + ")"
				}
			}
			sql += " DEFAULT " + value
		}
		return sql, nil
	}
	switch in.Operation {
	case "create-table":
		if len(in.Columns) < 1 || len(in.Columns) > 100 {
			return "", fmt.Errorf("select between 1 and 100 columns")
		}
		seen := map[string]bool{}
		var lines, primary []string
		for _, column := range in.Columns {
			key := strings.ToLower(column.Name)
			if seen[key] {
				return "", fmt.Errorf("duplicate column %s", column.Name)
			}
			seen[key] = true
			definition, err := columnSQL(column)
			if err != nil {
				return "", err
			}
			lines = append(lines, "  "+definition)
			if column.Primary {
				primary = append(primary, quote(column.Name))
			}
		}
		if len(primary) > 0 {
			lines = append(lines, "  PRIMARY KEY ("+strings.Join(primary, ", ")+")")
		}
		return "CREATE TABLE " + target + " (\n" + strings.Join(lines, ",\n") + "\n);", nil
	case "add-column":
		if len(in.Columns) != 1 || in.Columns[0].Primary {
			return "", fmt.Errorf("add exactly one column; manage primary keys separately")
		}
		if engineName == "duckdb" && !in.Columns[0].Nullable {
			return "", fmt.Errorf("DuckDB adds nullable columns; add the column first, then set NOT NULL in a separate statement")
		}
		if engineName == "sqlite" {
			value := strings.ToUpper(strings.TrimSpace(in.Columns[0].Default))
			if value == "CURRENT_DATE" || value == "CURRENT_TIMESTAMP" {
				return "", fmt.Errorf("SQLite cannot add a column with a time-expression default; prepare a table migration instead")
			}
		}
		definition, err := columnSQL(in.Columns[0])
		if err != nil {
			return "", err
		}
		keyword := " ADD COLUMN "
		if engineName == "mssql" || engineName == "sqlserver" {
			keyword = " ADD "
		}
		return "ALTER TABLE " + target + keyword + definition + ";", nil
	case "rename-table", "rename-column":
		if !validName(in.NewName) || in.Operation == "rename-column" && !validName(in.Name) {
			return "", fmt.Errorf("current and new names are required")
		}
		if engineName == "mssql" || engineName == "sqlserver" {
			kind := "OBJECT"
			if in.Operation == "rename-column" {
				target += "." + quote(in.Name)
				kind = "COLUMN"
			}
			literal := func(s string) string { return "N'" + strings.ReplaceAll(s, "'", "''") + "'" }
			return "EXEC sp_rename " + literal(target) + ", " + literal(in.NewName) + ", N'" + kind + "';", nil
		}
		if in.Operation == "rename-column" {
			return "ALTER TABLE " + target + " RENAME COLUMN " + quote(in.Name) + " TO " + quote(in.NewName) + ";", nil
		}
		return "ALTER TABLE " + target + " RENAME TO " + quote(in.NewName) + ";", nil
	case "drop-column":
		if !validName(in.Name) {
			return "", fmt.Errorf("column name is required")
		}
		return "ALTER TABLE " + target + " DROP COLUMN " + quote(in.Name) + ";", nil
	case "drop-table":
		return "DROP TABLE " + target + ";", nil
	default:
		return "", fmt.Errorf("unknown schema operation")
	}
}

func schemaColumnType(engineName, value string) (string, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	if m := schemaTypePattern.FindStringSubmatch(value); m != nil {
		if m[1] == "VARCHAR" {
			if m[2] == "" || m[3] != "" {
				return "", fmt.Errorf("use VARCHAR(length)")
			}
			length, _ := strconv.Atoi(m[2])
			if length < 1 || length > 4000 {
				return "", fmt.Errorf("VARCHAR length must be 1–4000")
			}
			if engineName == "mssql" || engineName == "sqlserver" {
				return fmt.Sprintf("NVARCHAR(%d)", length), nil
			}
			return fmt.Sprintf("VARCHAR(%d)", length), nil
		}
		if m[2] == "" {
			return "DECIMAL(18,2)", nil
		}
		precision, _ := strconv.Atoi(m[2])
		scale := 0
		if m[3] != "" {
			scale, _ = strconv.Atoi(m[3])
		}
		if precision < 1 || precision > 38 || scale > precision {
			return "", fmt.Errorf("DECIMAL precision must be 1–38 and scale no greater than precision")
		}
		return fmt.Sprintf("DECIMAL(%d,%d)", precision, scale), nil
	}
	allowed := map[string]bool{"TEXT": true, "INTEGER": true, "BIGINT": true, "BOOLEAN": true, "REAL": true, "DOUBLE": true, "DATE": true, "TIMESTAMP": true, "UUID": true, "JSON": true, "BLOB": true}
	if !allowed[value] {
		return "", fmt.Errorf("unsupported column type; use TEXT, INTEGER, BIGINT, BOOLEAN, REAL, DOUBLE, DATE, TIMESTAMP, UUID, JSON, BLOB, VARCHAR(n) or DECIMAL(p,s)")
	}
	switch engineName {
	case "mssql", "sqlserver":
		replacements := map[string]string{"TEXT": "NVARCHAR(MAX)", "BOOLEAN": "BIT", "DOUBLE": "FLOAT", "TIMESTAMP": "DATETIME2", "UUID": "UNIQUEIDENTIFIER", "JSON": "NVARCHAR(MAX)", "BLOB": "VARBINARY(MAX)"}
		if v := replacements[value]; v != "" {
			value = v
		}
	case "mysql", "mariadb":
		if value == "UUID" {
			value = "CHAR(36)"
		}
		if value == "TIMESTAMP" {
			value = "DATETIME"
		}
	case "postgres", "cockroachdb":
		if value == "BLOB" {
			value = "BYTEA"
		}
		if value == "DOUBLE" {
			value = "DOUBLE PRECISION"
		}
	case "sqlite":
		if value == "BOOLEAN" {
			value = "INTEGER"
		}
		if value == "UUID" || value == "JSON" || value == "TIMESTAMP" {
			value = "TEXT"
		}
	}
	return value, nil
}
