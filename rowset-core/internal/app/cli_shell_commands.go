package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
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
	// KEYS and the plain SCAN 0 MATCH form list keys as a table of key, type,
	// TTL and value, through the same cursor-based scan the key browser
	// uses; every other command runs as itself.
	pattern, listing := "", false
	switch {
	case verb == "KEYS" && len(args) == 2:
		pattern, listing = args[1], true
	case verb == "SCAN" && len(args) == 4 && args[1] == "0" && strings.EqualFold(args[2], "MATCH"):
		pattern, listing = args[3], true
	}
	if listing {
		body, _ := json.Marshal(map[string]any{"pattern": pattern, "limit": maxRows})
		return s.queryDocuments(ctx, path, "redis", database, string(body), maxRows)
	}
	var response struct {
		Result     any
		Truncated  bool
		DurationMS int64
	}
	if err := s.postCLIQuery(ctx, path+"/redis/command", map[string]any{"database": database, "args": args}, &response); err != nil {
		return cliResult{}, err
	}
	result := cliResult{Columns: []string{"result"}, Rows: [][]any{{response.Result}}, RowCount: 1, DurationMS: response.DurationMS, Truncated: response.Truncated}
	result.displayText = redisReplyText(response.Result, "")
	return result, nil
}

// redisReplyText formats a reply the way redis-cli does: "OK", (integer) 3,
// (nil), "quoted strings" and numbered array items.
func redisReplyText(value any, indent string) string {
	switch reply := value.(type) {
	case nil:
		return "(nil)\n"
	case json.Number:
		if strings.ContainsAny(reply.String(), ".eE") {
			return "(double) " + reply.String() + "\n"
		}
		return "(integer) " + reply.String() + "\n"
	case float64:
		return "(integer) " + strconv.FormatFloat(reply, 'f', -1, 64) + "\n"
	case bool:
		if reply {
			return "(integer) 1\n"
		}
		return "(integer) 0\n"
	case string:
		if reply == "OK" || reply == "PONG" || reply == "QUEUED" {
			return reply + "\n"
		}
		return strconv.Quote(reply) + "\n"
	case []any:
		if len(reply) == 0 {
			return "(empty array)\n"
		}
		var out strings.Builder
		width := len(strconv.Itoa(len(reply)))
		for index, item := range reply {
			label := fmt.Sprintf("%*d) ", width, index+1)
			if index > 0 {
				out.WriteString(indent)
			}
			out.WriteString(label + redisReplyText(item, indent+strings.Repeat(" ", len(label))))
		}
		return out.String()
	case map[string]any:
		keys := make([]string, 0, len(reply))
		for key := range reply {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		items := make([]any, 0, len(keys)*2)
		for _, key := range keys {
			items = append(items, key, reply[key])
		}
		return redisReplyText(items, indent)
	default:
		return fmt.Sprint(reply) + "\n"
	}
}

// elasticsearchRequestPattern is a Kibana Dev Tools request line.
var elasticsearchRequestPattern = regexp.MustCompile(`(?i)^\s*(GET|HEAD|POST|PUT|DELETE)\s+(\S+)[ \t]*(?:\r?\n|$)`)

// elasticsearchShell runs "GET /orders/_search" and the rest of Kibana's
// Dev Tools requests: the first line is the method and path, the lines
// after it the body (a JSON object, or NDJSON for _bulk and _msearch).
// Hits come back as a table of _id and _source fields, anything else as
// indented JSON, _cat as its text.
func (s *cliSession) elasticsearchShell(ctx context.Context, path, source string) (cliResult, error) {
	match := elasticsearchRequestPattern.FindStringSubmatchIndex(source)
	if match == nil {
		return cliResult{}, fmt.Errorf("enter a request such as GET /orders/_search")
	}
	payload := map[string]any{"method": source[match[2]:match[3]], "path": source[match[4]:match[5]]}
	if body := strings.TrimSpace(source[match[1]:]); body != "" {
		if json.Valid([]byte(body)) {
			payload["body"] = json.RawMessage(body)
		} else {
			payload["text"] = body + "\n"
		}
	}
	var response struct {
		Result     json.RawMessage
		Text       string
		Truncated  bool
		DurationMS int64
	}
	if err := s.postCLIQuery(ctx, path+"/elasticsearch/request", payload, &response); err != nil {
		return cliResult{}, err
	}
	result := cliResult{DurationMS: response.DurationMS, Truncated: response.Truncated}
	if hits, ok := elasticsearchHitsTable(response.Result); ok {
		result.Columns, result.Rows, result.RowCount = hits.Columns, hits.Rows, int64(len(hits.Rows))
		return result, nil
	}
	result.Columns, result.RowCount = []string{"result"}, 1
	if response.Text != "" {
		result.Rows, result.displayText = [][]any{{response.Text}}, strings.TrimRight(response.Text, "\n")+"\n"
		return result, nil
	}
	var indented bytes.Buffer
	if json.Indent(&indented, response.Result, "", "  ") != nil {
		indented.Reset()
		indented.Write(response.Result)
	}
	var value any
	_ = json.Unmarshal(response.Result, &value)
	result.Rows, result.displayText = [][]any{{value}}, indented.String()+"\n"
	return result, nil
}

// elasticsearchHitsTable reads a search response's hits as rows of _id and
// the _source fields, in the order of the union of their names.
func elasticsearchHitsTable(raw json.RawMessage) (cliResult, bool) {
	var response struct {
		Hits *struct {
			Hits []struct {
				ID     string         `json:"_id"`
				Source map[string]any `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Hits == nil || len(response.Hits.Hits) == 0 {
		return cliResult{}, false
	}
	seen := map[string]bool{}
	var fields []string
	for _, hit := range response.Hits.Hits {
		for name := range hit.Source {
			if !seen[name] {
				seen[name] = true
				fields = append(fields, name)
			}
		}
	}
	sort.Strings(fields)
	table := cliResult{Columns: append([]string{"_id"}, fields...)}
	for _, hit := range response.Hits.Hits {
		row := []any{hit.ID}
		for _, name := range fields {
			row = append(row, hit.Source[name])
		}
		table.Rows = append(table.Rows, row)
	}
	return table, true
}
