package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func shellDatabaseCommand(source string) (string, bool) {
	fields := strings.Fields(strings.TrimSuffix(strings.TrimSpace(source), ";"))
	if len(fields) != 2 {
		return "", false
	}
	switch strings.ToLower(fields[0]) {
	case "use", "\\use", "\\c", "\\connect":
		return strings.Trim(fields[1], "`\""), true
	}
	return "", false
}

func (s *cliSession) shellMetadata(ctx context.Context, connection cliConnection, database, source string) (cliResult, bool, error) {
	if result, handled, err := s.shellObjectMetadata(ctx, connection, database, source); handled {
		return result, true, err
	}
	command := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(source), ";"))
	path := "/connections/" + url.PathEscape(connection.ID)
	if database == "" {
		database = connection.Database
	}
	result := cliResult{}
	switch command {
	case "show dbs", "show databases", "show databases;", "\\l", "\\list", ".databases":
		var response struct{ Databases []string }
		err := s.sessionRequest(ctx, http.MethodGet, path+"/databases", nil, &response)
		result.Columns = []string{"database"}
		for _, name := range response.Databases {
			result.Rows = append(result.Rows, []any{name})
		}
		result.RowCount = int64(len(result.Rows))
		if connection.Engine == "mongodb" && err == nil {
			mongoMetadataDisplay(command, &result)
		}
		return result, true, err
	case "db", "db.getname()":
		if connection.Engine != "mongodb" {
			return result, false, nil
		}
		result.Columns, result.Rows, result.RowCount = []string{"database"}, [][]any{{database}}, 1
		mongoMetadataDisplay(command, &result)
		return result, true, nil
	case "show tables", "show collections", "db.getcollectionnames()", "\\dt", "\\d", "\\describe", ".tables", "describe tables":
		var response struct{ Schemas []shellSchema }
		err := s.sessionRequest(ctx, http.MethodGet, path+"/schema?"+url.Values{"database": {database}}.Encode(), nil, &response)
		result.Columns = []string{"schema", "name", "type"}
		for _, schema := range response.Schemas {
			for _, table := range schema.Tables {
				result.Rows = append(result.Rows, []any{schema.Name, table.Name, "table"})
			}
			for _, view := range schema.Views {
				result.Rows = append(result.Rows, []any{schema.Name, view.Name, "view"})
			}
		}
		result.RowCount = int64(len(result.Rows))
		if connection.Engine == "mongodb" && err == nil {
			mongoMetadataDisplay(command, &result)
		}
		return result, true, err
	}
	return result, false, nil
}

// Convert the native scan and string/hash commands supported by Core to
// its governed endpoints.
func (s *cliSession) redisShell(ctx context.Context, path, database, source string, maxRows int) (cliResult, error) {
	p := mongoShellParser{text: source}
	var args []string
	for {
		p.space()
		if p.at >= len(p.text) {
			break
		}
		var value string
		var err error
		if p.text[p.at] == '"' || p.text[p.at] == '\'' {
			value, err = p.quoted()
		} else {
			start := p.at
			for p.at < len(p.text) && p.text[p.at] != ' ' && p.text[p.at] != '\t' {
				p.at++
			}
			value = p.text[start:p.at]
		}
		if err != nil {
			return cliResult{}, err
		}
		args = append(args, value)
	}
	if len(args) == 0 {
		return cliResult{}, fmt.Errorf("enter a Redis command")
	}
	verb := strings.ToUpper(args[0])
	if (verb == "SET" && len(args) == 3) || (verb == "HSET" && len(args) == 4) || (verb == "DEL" && len(args) == 2) {
		input := map[string]any{"database": database, "key": args[1]}
		endpoint := "/redis/write"
		switch verb {
		case "SET":
			input["type"], input["value"] = "string", args[2]
		case "HSET":
			input["type"], input["field"], input["value"] = "hash", args[2], args[3]
		case "DEL":
			endpoint = "/redis/delete"
		}
		var response struct {
			DurationMS   int64
			DeletedCount int64
		}
		err := s.postCLIQuery(ctx, path+endpoint, input, &response)
		value := any("OK")
		if verb == "DEL" {
			value = response.DeletedCount
		}
		return cliResult{Columns: []string{"result"}, Rows: [][]any{{value}}, RowCount: 1, DurationMS: response.DurationMS}, err
	}
	pattern := "*"
	switch {
	case verb == "KEYS" && len(args) == 2:
		pattern = args[1]
	case verb == "GET" && len(args) == 2:
		pattern = strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[").Replace(args[1])
	case verb == "SCAN" && len(args) >= 2 && args[1] == "0":
		for i := 2; i < len(args); i += 2 {
			if i+1 >= len(args) {
				return cliResult{}, fmt.Errorf("SCAN option needs a value")
			}
			switch strings.ToUpper(args[i]) {
			case "MATCH":
				pattern = args[i+1]
			default:
				return cliResult{}, fmt.Errorf("supported SCAN form: SCAN 0 MATCH pattern")
			}
		}
	default:
		return cliResult{}, fmt.Errorf("supported Redis commands: GET key, KEYS pattern, SCAN 0 MATCH pattern, SET key value, HSET key field value, DEL key, SELECT database")
	}
	body, _ := json.Marshal(map[string]any{"pattern": pattern, "limit": maxRows})
	result, err := s.queryDocuments(ctx, path, "redis", database, string(body), maxRows)
	if verb == "GET" && err == nil {
		rows := [][]any{{nil}}
		for _, row := range result.Rows {
			if row[0] == args[1] {
				if row[1] != "string" {
					return cliResult{}, fmt.Errorf("WRONGTYPE key is not a string")
				}
				rows = [][]any{{row[3]}}
				break
			}
		}
		result.Columns, result.Rows, result.RowCount = []string{"value"}, rows, 1
	}
	return result, err
}
