package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func shellTableQuery(engineName, schema, name string, limit int) string {
	if engineName == "mongodb" {
		collection, _ := json.Marshal(name)
		return fmt.Sprintf("db.getCollection(%s).find({}).limit(%d)", collection, limit)
	}
	switch engineName {
	case "redis", "valkey", "elasticsearch":
		return ""
	}
	target := engine.QuoteIdentifier(engineName, name)
	if schema != "" {
		target = engine.QuoteIdentifier(engineName, schema) + "." + target
	}
	if engineName == "mssql" || engineName == "sqlserver" {
		return fmt.Sprintf("SELECT TOP (%d) * FROM %s;", limit, target)
	}
	return fmt.Sprintf("SELECT * FROM %s LIMIT %d;", target, limit)
}

func shellIndexDescription(index engine.Index) string {
	parts := []string{strings.Join(index.Columns, ", ")}
	if index.Primary {
		parts = append(parts, "PRIMARY")
	} else if index.Unique {
		parts = append(parts, "UNIQUE")
	}
	if len(index.IncludedColumns) > 0 {
		parts = append(parts, "INCLUDE ("+strings.Join(index.IncludedColumns, ", ")+")")
	}
	if index.Filter != "" {
		parts = append(parts, "WHERE "+index.Filter)
	}
	return strings.Join(parts, " · ")
}

func shellObjectName(engineName, argument string) ([]sqlguard.Token, error) {
	tokens, err := sqlguard.LexDialect(sqlguard.DialectForEngine(engineName), strings.TrimSuffix(strings.TrimSpace(argument), ";"))
	if err != nil {
		return nil, err
	}
	if len(tokens) == 1 && tokens[0].Identifier {
		return tokens, nil
	}
	if len(tokens) == 3 && tokens[0].Identifier && tokens[1].Text == "." && tokens[2].Identifier {
		return []sqlguard.Token{tokens[0], tokens[2]}, nil
	}
	return nil, fmt.Errorf("use a table name or schema.table; quote names containing spaces or dots")
}

func (s *cliSession) shellObjectMetadata(ctx context.Context, connection cliConnection, database, source string) (cliResult, bool, error) {
	command, argument := shellCommandParts(source)
	switch command {
	case `\d`, `\describe`, `\indexes`, `\di`, `\ddl`:
	default:
		return cliResult{}, false, nil
	}
	argument = strings.TrimSpace(argument)
	if argument == "" && (command == `\d` || command == `\describe`) {
		return cliResult{}, false, nil
	}
	if argument == "" && command == `\ddl` {
		return cliResult{}, true, fmt.Errorf("usage: \\ddl schema.table")
	}
	var names []sqlguard.Token
	var err error
	if argument != "" {
		names, err = shellObjectName(connection.Engine, argument)
		if err != nil {
			return cliResult{}, true, err
		}
	}
	if database == "" {
		database = connection.Database
	}
	if connection.Engine == "mongodb" && (command == `\indexes` || command == `\di`) {
		if len(names) == 0 {
			return cliResult{}, true, fmt.Errorf("choose a collection: \\indexes orders or db.orders.getIndexes()")
		}
		if len(names) == 2 && shellTokenName(names[0]) != database {
			return cliResult{}, true, fmt.Errorf("switch databases with USE before inspecting this collection")
		}
		result, err := s.mongoShellIndexes(ctx, connection.ID, database, shellTokenName(names[len(names)-1]))
		return result, true, err
	}
	var response struct {
		Schemas  []shellSchema
		Warnings []string
	}
	params := url.Values{"database": {database}}
	path := "/connections/" + url.PathEscape(connection.ID)
	if err := s.sessionRequest(ctx, http.MethodGet, path+"/schema?"+params.Encode(), nil, &response); err != nil {
		return cliResult{}, true, err
	}
	result := cliResult{PolicyNotice: strings.Join(response.Warnings, " · ")}
	type object struct {
		schema string
		table  shellTable
		kind   string
	}
	var matches []object
	match := func(token sqlguard.Token, value string) bool {
		return shellTokenName(token) == value || !token.Quoted && strings.EqualFold(shellTokenName(token), value)
	}
	for _, schema := range response.Schemas {
		if len(names) == 2 && !match(names[0], schema.Name) {
			continue
		}
		for _, group := range []struct {
			tables []shellTable
			kind   string
		}{{schema.Tables, "table"}, {schema.Views, "view"}} {
			for _, table := range group.tables {
				if len(names) == 0 || match(names[len(names)-1], table.Name) {
					matches = append(matches, object{schema.Name, table, group.kind})
				}
			}
		}
	}
	if len(names) > 0 && len(matches) != 1 {
		if len(matches) == 0 {
			return cliResult{}, true, fmt.Errorf("object %s was not found in %s", argument, database)
		}
		return cliResult{}, true, fmt.Errorf("object %s is ambiguous; use schema.table", argument)
	}
	switch command {
	case `\indexes`, `\di`:
		result.Columns = []string{"schema", "table", "index", "columns", "unique", "primary", "include", "predicate"}
		for _, object := range matches {
			for _, index := range object.table.Indexes {
				result.Rows = append(result.Rows, []any{object.schema, object.table.Name, index.Name, strings.Join(index.Columns, ", "), index.Unique, index.Primary, strings.Join(index.IncludedColumns, ", "), index.Filter})
			}
		}
	case `\ddl`:
		if !engine.EngineCapabilities(connection.Engine).DDL {
			return cliResult{}, true, fmt.Errorf("DDL viewing is unavailable for this engine")
		}
		object := matches[0]
		params.Set("schema", object.schema)
		params.Set("name", object.table.Name)
		params.Set("kind", object.kind)
		var definition struct{ SQL string }
		if err := s.sessionRequest(ctx, http.MethodGet, path+"/ddl?"+params.Encode(), nil, &definition); err != nil {
			return cliResult{}, true, err
		}
		result.Columns, result.Rows = []string{"ddl"}, [][]any{{definition.SQL}}
		lines := strings.Split(definition.SQL, "\n")
		for i := range lines {
			lines[i] = terminalCell(lines[i])
		}
		result.displayText = strings.Join(lines, "\n") + "\n"
	default:
		result.Columns = []string{"column", "type", "nullable", "primary", "references", "default", "generated", "comment"}
		for _, column := range matches[0].table.Columns {
			result.Rows = append(result.Rows, []any{column.Name, column.DataType, column.Nullable, column.PK, column.References, column.Default, column.Generated, column.Comment})
		}
	}
	result.RowCount = int64(len(result.Rows))
	return result, true, nil
}

func (s *cliSession) mongoShellIndexes(ctx context.Context, connectionID, database, collection string) (cliResult, error) {
	params := url.Values{"database": {database}, "collection": {collection}}
	var response struct{ Indexes []json.RawMessage }
	err := s.sessionRequest(ctx, http.MethodGet, "/connections/"+url.PathEscape(connectionID)+"/documents/indexes?"+params.Encode(), nil, &response)
	result := cliResult{Columns: []string{"name", "key", "options"}}
	for _, raw := range response.Indexes {
		var index map[string]any
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.UseNumber()
		if decodeErr := decoder.Decode(&index); decodeErr != nil {
			return result, decodeErr
		}
		name, key := index["name"], index["key"]
		delete(index, "name")
		delete(index, "key")
		delete(index, "v")
		delete(index, "ns")
		result.Rows = append(result.Rows, []any{name, key, index})
	}
	result.RowCount = int64(len(result.Rows))
	if err == nil {
		result.displayText, err = mongoDisplayDocuments(response.Indexes, false)
	}
	return result, err
}
