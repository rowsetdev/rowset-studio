package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/term"
)

type cliConnection struct {
	Username    string `json:"connectionUsername"`
	ReadOnly    bool   `json:"readOnly"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Alias       string `json:"alias"`
	Engine      string `json:"engine"`
	Database    string `json:"database"`
	Environment string `json:"environment"`
}

type cliSession struct {
	base   string
	client *http.Client
	mu     sync.RWMutex
	token  string
}

type cliResult struct {
	completionCollection string
	completionFields     []string
	displayText          string
	Columns              []string `json:"columns"`
	Rows                 [][]any  `json:"rows"`
	RowCount             int64    `json:"rowCount"`
	RowsAffected         int64    `json:"rowsAffected,omitempty"`
	DurationMS           int64    `json:"durationMs"`
	Truncated            bool     `json:"truncated"`
	PolicyNotice         string   `json:"policyNotice,omitempty"`
	Error                string   `json:"error,omitempty"`
	// More holds the results after the first, from a script of several
	// statements or a batch that returned several results.
	More []cliResult `json:"more,omitempty"`
}

func runCLI(command string, args []string) error {
	if command == "connections" && len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	commandName := "rowset " + command
	if command == "shell" {
		commandName = "rowsetsh"
	}
	flags := flag.NewFlagSet(commandName, flag.ContinueOnError)
	format, selector, database, source, file := "table", "", "", "", ""
	name, outputPath := "", ""
	maxRows := 100
	if command == "dataset" {
		flags.StringVar(&name, "name", "", "saved connection name (default: filename without extension)")
	}
	if command != "dataset" {
		formats := "output format (table, json, csv)"
		if command == "query" {
			formats = "output format (table, json, csv, parquet)"
		}
		flags.StringVar(&format, "format", format, formats)
	}
	if command == "shell" || command == "query" {
		flags.StringVar(&selector, "connection", "", "saved connection name, alias or ID")
		flags.StringVar(&database, "database", "", "database or keyspace override")
		flags.IntVar(&maxRows, "max-rows", maxRows, "maximum returned rows (1–10000)")
	}
	if command == "query" {
		flags.StringVar(&source, "sql", "", "statement to run")
		flags.StringVar(&file, "file", "", "file containing the statement (default: stdin)")
		flags.StringVar(&outputPath, "output", "", "path for a Parquet export")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if command == "dataset" {
		if flags.NArg() != 1 {
			return errors.New("usage: rowset dataset [--name name] <file>")
		}
		return importCLIDataset(flags.Arg(0), name)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if format != "table" && format != "json" && format != "csv" && (format != "parquet" || command != "query") {
		return errors.New("unsupported --format; run the command with --help")
	}
	if maxRows < 1 || maxRows > 10000 {
		return errors.New("--max-rows must be between 1 and 10000")
	}
	if command == "query" {
		if selector == "" {
			return errors.New("--connection is required; run rowset connections to see your saved connections")
		}
		var err error
		source, err = cliQuerySource(source, file)
		if err != nil {
			return err
		}
	}
	if command == "shell" && (!term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
		return errors.New("rowsetsh needs an interactive terminal; use rowset query for pipes and scripts")
	}
	if outputPath != "" && format != "parquet" {
		return errors.New("--output requires --format parquet")
	}
	if format == "parquet" && outputPath == "" && term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("use --output or redirect Parquet output to a file")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	session, connections, err := connectCLI(ctx)
	cancel()
	if err != nil {
		return err
	}
	defer session.close()
	switch command {
	case "connections":
		if format == "json" {
			return json.NewEncoder(os.Stdout).Encode(connections)
		}
		return printCLIConnections(os.Stdout, connections, format)
	case "shell":
		return runShell(session, connections, selector, database, format, maxRows)
	default:
		connection, err := selectCLIConnection(connections, selector)
		if err != nil {
			return err
		}
		if format == "parquet" {
			return exportCLIParquet(session, connection, database, source, outputPath)
		}
		return executeCLI(session, connection, database, source, format, maxRows)
	}
}

func importCLIDataset(path, name string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	filename := filepath.Base(path)
	if name == "" {
		name = strings.TrimSuffix(filename, filepath.Ext(filename))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	session, _, err := connectCLI(ctx)
	if err != nil {
		return err
	}
	defer session.close()
	params := url.Values{"name": {name}, "file": {filename}}
	var connection cliConnection
	if _, err := session.request(ctx, http.MethodPost, "/local/datasets?"+params.Encode(), file, session.token, &connection); err != nil {
		return err
	}
	return printCLIConnections(os.Stdout, []cliConnection{connection}, "table")
}

func cliQuerySource(source, file string) (string, error) {
	if source != "" && file != "" {
		return "", errors.New("choose --sql or --file")
	}
	if source == "" {
		var input io.Reader = os.Stdin
		if file != "" && file != "-" {
			f, err := os.Open(file)
			if err != nil {
				return "", err
			}
			defer f.Close()
			input = f
		} else if file == "" && term.IsTerminal(int(os.Stdin.Fd())) {
			return "", errors.New("provide --sql, --file or pipe a statement on stdin")
		}
		const limit = 1 << 20
		raw, err := io.ReadAll(io.LimitReader(input, limit+1))
		if err != nil {
			return "", err
		}
		if len(raw) > limit {
			return "", errors.New("query exceeds 1 MiB")
		}
		source = string(raw)
	}
	if strings.TrimSpace(source) == "" {
		return "", errors.New("query is empty")
	}
	return source, nil
}

func connectCLI(ctx context.Context) (*cliSession, []cliConnection, error) {
	base, ticket, err := localService()
	if err != nil {
		return nil, nil, err
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, nil, err
	}
	session := &cliSession{base: base, client: &http.Client{
		Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	session.token, err = session.login(ctx, "/auth/local", map[string]string{"ticket": ticket})
	if err != nil {
		return nil, nil, err
	}
	connections, err := session.connections(ctx)
	if err != nil {
		session.close()
		return nil, nil, err
	}
	return session, connections, nil
}

func (s *cliSession) connections(ctx context.Context) ([]cliConnection, error) {
	var data struct{ Connections []cliConnection }
	err := s.sessionRequest(ctx, http.MethodGet, "/connections", nil, &data)
	return data.Connections, err
}

func (s *cliSession) login(ctx context.Context, path string, input any) (string, error) {
	var data struct{ AccessToken string }
	if _, err := s.request(ctx, http.MethodPost, path, input, "", &data); err != nil {
		return "", err
	}
	if data.AccessToken == "" {
		return "", errors.New("Rowset did not issue a session")
	}
	return data.AccessToken, nil
}

func (s *cliSession) close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// Revoke this refresh cookie only. Logging out with a bearer token
	// revokes the owner's other sessions, including any open Studio tabs.
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.request(ctx, http.MethodPost, "/auth/logout", nil, "", nil)
}

func (s *cliSession) request(ctx context.Context, method, path string, input any, token string, output any) (int, error) {
	var body io.Reader
	reader, raw := input.(io.Reader)
	if raw {
		body = reader
	} else if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+"/api"+path, body)
	if err != nil {
		return 0, err
	}
	if raw {
		req.Header.Set("Content-Type", "application/octet-stream")
	} else if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	sets, wantsSets := output.(*cliResultSets)
	if wantsSets {
		req.Header.Set("Accept", "application/x-ndjson")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var data struct{ Error struct{ Message string } }
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&data)
		if data.Error.Message != "" {
			return res.StatusCode, errors.New(data.Error.Message)
		}
		return res.StatusCode, fmt.Errorf("Rowset returned %s", res.Status)
	}
	if output == nil {
		return res.StatusCode, nil
	}
	if wantsSets {
		return res.StatusCode, sets.readFrom(res.Header.Get("Content-Type"), res.Body)
	}
	if writer, ok := output.(io.Writer); ok {
		if res.Header.Get("X-Rowset-Truncated") == "true" {
			fmt.Fprintln(os.Stderr, "Export stopped at the connection's configured row limit.")
		}
		_, err := io.Copy(writer, res.Body)
		return res.StatusCode, err
	}
	decoder := json.NewDecoder(res.Body)
	decoder.UseNumber()
	return res.StatusCode, decoder.Decode(output)
}

func (s *cliSession) query(ctx context.Context, connection cliConnection, database, sql string, maxRows int) (cliResult, error) {
	if result, handled, err := s.shellMetadata(ctx, connection, database, sql); handled {
		return result, err
	}
	path := "/connections/" + url.PathEscape(connection.ID)
	if (connection.Engine == "redis" || connection.Engine == "valkey") && !strings.HasPrefix(strings.TrimSpace(sql), "{") {
		return s.redisShell(ctx, path, database, sql, maxRows)
	}
	if connection.Engine == "elasticsearch" && elasticsearchRequestPattern.MatchString(sql) {
		return s.elasticsearchShell(ctx, path, sql)
	}
	switch connection.Engine {
	case "cassandra":
		return s.runScript(ctx, path+"/cassandra/query", connection.Engine, database, sql, maxRows)
	case "mongodb", "redis", "valkey", "elasticsearch":
		return s.queryDocuments(ctx, path, connection.Engine, database, sql, maxRows)
	default:
		return s.runScript(ctx, path+"/query", connection.Engine, database, sql, maxRows)
	}
}

func (s *cliSession) postCLIQuery(ctx context.Context, path string, input, output any) error {
	return s.sessionRequest(ctx, http.MethodPost, path, input, output)
}

func (s *cliSession) sessionRequest(ctx context.Context, method, path string, input, output any) error {
	_, err := s.sessionRequestStatus(ctx, method, path, input, output)
	return err
}

func (s *cliSession) sessionRequestStatus(ctx context.Context, method, path string, input, output any) (int, error) {
	s.mu.RLock()
	token := s.token
	s.mu.RUnlock()
	status, err := s.request(ctx, method, path, input, token, output)
	if status != http.StatusUnauthorized {
		return status, err
	}
	fresh, err := s.refresh(ctx, token)
	if err != nil {
		return status, err
	}
	return s.request(ctx, method, path, input, fresh, output)
}

func (s *cliSession) refresh(ctx context.Context, expired string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == expired {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// The refresh cookie rotates. Cancelling one tab's query must not
		// interrupt that rotation while other tabs share the same session.
		refreshContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		token, err := s.login(refreshContext, "/auth/refresh", nil)
		if err != nil {
			return "", err
		}
		s.token = token
	}
	return s.token, nil
}

func (s *cliSession) queryDocuments(ctx context.Context, path, engine, database, source string, maxRows int) (cliResult, error) {
	var input map[string]json.RawMessage
	if engine == "mongodb" && !strings.HasPrefix(strings.TrimSpace(source), "{") {
		suffix, parsed, err := parseMongoShell(source)
		if err != nil {
			return cliResult{}, err
		}
		input = parsed
		if suffix == "/documents/indexes" {
			var collection string
			_ = json.Unmarshal(input["collection"], &collection)
			connectionID, err := url.PathUnescape(strings.TrimPrefix(path, "/connections/"))
			if err != nil {
				return cliResult{}, err
			}
			return s.mongoShellIndexes(ctx, connectionID, database, collection)
		}
		path += suffix
	} else if err := json.Unmarshal([]byte(source), &input); err != nil || input == nil {
		return cliResult{}, errors.New("enter a JSON query object")
	}
	limitKey := "limit"
	switch engine {
	case "mongodb":
		if strings.Contains(path, "/documents/") {
			break
		} else if _, pipeline := input["pipeline"]; pipeline {
			path += "/documents/aggregate"
		} else {
			path += "/documents/find"
		}
	case "redis", "valkey":
		path += "/redis/scan"
	default:
		path += "/elasticsearch/search"
		limitKey = "size"
	}
	if database != "" && engine != "elasticsearch" {
		input["database"], _ = json.Marshal(database)
	}
	read := !strings.Contains(path, "/documents/") || strings.HasSuffix(path, "/find") || strings.HasSuffix(path, "/aggregate")
	if read {
		var limit int
		if raw, ok := input[limitKey]; !ok || json.Unmarshal(raw, &limit) == nil && (limit == 0 || limit > maxRows) {
			input[limitKey], _ = json.Marshal(maxRows)
		}
	}
	var response struct {
		Documents []json.RawMessage
		Entries   []struct {
			Key, Type string
			TTL       int64
			Value     any
		}
		Cursor        uint64
		DurationMS    int64
		Truncated     bool
		Aggregations  any
		SearchAfter   any
		ID            any
		IDs           []any
		MatchedCount  int64
		ModifiedCount int64
		DeletedCount  int64
		Result        any
	}
	if err := s.postCLIQuery(ctx, path, input, &response); err != nil {
		return cliResult{}, err
	}
	result := cliResult{DurationMS: response.DurationMS, Truncated: response.Truncated}
	if strings.HasSuffix(path, "/documents/ddl") {
		// createIndex prints the index name, the rest { ok: 1 }, as mongosh does.
		result.Columns, result.Rows, result.RowCount = []string{"result"}, [][]any{{response.Result}}, 1
		if name, ok := response.Result.(string); ok {
			result.displayText = name + "\n"
		} else {
			result.displayText = "{ ok: 1 }\n"
		}
		return result, nil
	}
	if !read {
		switch {
		case strings.HasSuffix(path, "/insert"):
			result.Columns, result.Rows = []string{"insertedId"}, [][]any{{response.ID}}
		case strings.HasSuffix(path, "/insertMany"):
			result.Columns, result.Rows = []string{"insertedIds"}, [][]any{{response.IDs}}
		case strings.HasSuffix(path, "/update"):
			result.Columns, result.Rows = []string{"matchedCount", "modifiedCount"}, [][]any{{response.MatchedCount, response.ModifiedCount}}
		case strings.HasSuffix(path, "/delete"):
			result.Columns, result.Rows = []string{"deletedCount"}, [][]any{{response.DeletedCount}}
		}
		if engine == "mongodb" {
			ack := bson.D{{Key: "acknowledged", Value: true}}
			for i, column := range result.Columns {
				value := result.Rows[0][i]
				if column == "insertedIds" {
					ids := bson.D{}
					for j, id := range response.IDs {
						ids = append(ids, bson.E{Key: strconv.Itoa(j), Value: mongoDisplayScalar(id)})
					}
					value = ids
				} else if column == "insertedId" {
					value = mongoDisplayScalar(value)
				} else if count, ok := value.(int64); ok {
					value = int(count)
				}
				ack = append(ack, bson.E{Key: column, Value: value})
			}
			result.displayText = mongoDisplayValue(ack, 0) + "\n"
		}
		result.RowCount = int64(len(result.Rows))
		return result, nil
	}
	if engine == "redis" || engine == "valkey" {
		result.Columns = []string{"key", "type", "ttl", "value"}
		for _, item := range response.Entries {
			result.Rows = append(result.Rows, []any{item.Key, item.Type, item.TTL, item.Value})
		}
		result.Truncated = response.Truncated || response.Cursor != 0
		switch {
		case response.Cursor != 0:
			result.PolicyNotice = fmt.Sprintf("More keys remain (cursor %d).", response.Cursor)
		case result.Truncated:
			result.PolicyNotice = "More keys match than the limit; narrow the pattern or raise the limit."
		}
	} else {
		result.Columns = []string{"document"}
		if response.Aggregations != nil || response.SearchAfter != nil {
			result.Rows = append(result.Rows, []any{map[string]any{"_aggregations": response.Aggregations, "_searchAfter": response.SearchAfter}})
		}
		for _, raw := range response.Documents {
			var document any
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.UseNumber()
			if err := decoder.Decode(&document); err != nil {
				return cliResult{}, err
			}
			result.Rows = append(result.Rows, []any{document})
		}
		if engine == "mongodb" {
			method := mongoNativeMethod(source)
			text, err := mongoDisplayDocuments(response.Documents, method == "findOne")
			if err != nil {
				return cliResult{}, err
			}
			result.displayText = text
			if display, row, ok := mongoScalarResult(method, response.Documents); ok {
				result.displayText, result.Columns, result.Rows = display, []string{method}, [][]any{{row}}
			}
		}
	}
	if engine == "mongodb" && strings.HasSuffix(path, "/documents/find") {
		_ = json.Unmarshal(input["collection"], &result.completionCollection)
		seen := map[string]bool{}
		for _, row := range result.Rows {
			if fields, ok := row[0].(map[string]any); ok {
				for name := range fields {
					if !seen[name] {
						seen[name] = true
						result.completionFields = append(result.completionFields, name)
					}
				}
			}
		}
	}
	result.RowCount = int64(len(result.Rows))
	return result, nil
}

func selectCLIConnection(connections []cliConnection, selector string) (cliConnection, error) {
	var matches []cliConnection
	for _, connection := range connections {
		if connection.ID == selector {
			return connection, nil
		}
		if strings.EqualFold(connection.Name, selector) || connection.Alias != "" && strings.EqualFold(connection.Alias, selector) {
			matches = append(matches, connection)
		}
	}
	switch len(matches) {
	case 0:
		return cliConnection{}, fmt.Errorf("no saved connection matches %q", selector)
	case 1:
		return matches[0], nil
	default:
		return cliConnection{}, fmt.Errorf("%q matches multiple connections; use a connection ID", selector)
	}
}

func printCLIConnections(w io.Writer, connections []cliConnection, format string) error {
	columns := []string{"Name", "Alias", "Engine", "Database", "ID"}
	rows := make([][]any, 0, len(connections))
	for _, connection := range connections {
		rows = append(rows, []any{connection.Name, connection.Alias, connection.Engine, connection.Database, connection.ID})
	}
	return printCLIRows(w, columns, rows, format)
}

func executeCLI(session *cliSession, connection cliConnection, database, source, format string, maxRows int) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	result, err := session.query(ctx, connection, database, source, maxRows)
	if err != nil && len(result.Columns) == 0 && len(result.More) == 0 {
		return err
	}
	// The results of the statements that ran are printed before the error
	// that stopped the script.
	if format == "json" {
		if encodeErr := json.NewEncoder(os.Stdout).Encode(result); encodeErr != nil {
			return encodeErr
		}
		return err
	}
	for index, set := range result.results() {
		if index > 0 && format == "table" {
			fmt.Fprintln(os.Stdout)
		}
		if format == "table" && set.displayText != "" {
			fmt.Fprint(os.Stdout, set.displayText)
		} else if printErr := printCLIRows(os.Stdout, set.Columns, set.Rows, format); printErr != nil {
			return printErr
		}
		fmt.Fprintln(os.Stderr, cliResultSummary(connection.Engine, set))
		if set.PolicyNotice != "" {
			fmt.Fprintln(os.Stderr, terminalCell(set.PolicyNotice))
		} else if set.Truncated {
			fmt.Fprintln(os.Stderr, "Result was truncated.")
		}
	}
	return err
}

func exportCLIParquet(session *cliSession, connection cliConnection, database, source, outputPath string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	path := "/connections/" + url.PathEscape(connection.ID) + "/export"
	input := map[string]string{"sql": source, "database": database, "format": "parquet"}
	if outputPath == "" {
		return session.postCLIQuery(ctx, path, input, os.Stdout)
	}
	file, err := os.CreateTemp(filepath.Dir(outputPath), ".rowset-*.parquet")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = session.postCLIQuery(ctx, path, input, file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), outputPath)
}

func terminalCell(text string) string {
	var output strings.Builder
	for _, r := range text {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			quoted := strconv.QuoteRune(r)
			output.WriteString(quoted[1 : len(quoted)-1])
		} else {
			output.WriteRune(r)
		}
	}
	return output.String()
}

func printCLIRows(w io.Writer, columns []string, rows [][]any, format string) error {
	if len(columns) == 0 {
		return nil
	}
	if format == "csv" {
		csvWriter := csv.NewWriter(w)
		if err := csvWriter.Write(columns); err != nil {
			return err
		}
		for _, row := range rows {
			values := make([]string, 0, len(row))
			for _, cell := range row {
				value := ""
				if cell != nil {
					value = cliCellText(cell)
				}
				values = append(values, value)
			}
			if err := csvWriter.Write(values); err != nil {
				return err
			}
		}
		csvWriter.Flush()
		return csvWriter.Error()
	}
	return printCLITable(w, columns, rows)
}

func cliCellText(cell any) string {
	switch cell.(type) {
	case map[string]any, []any:
		if data, err := json.Marshal(cell); err == nil {
			return string(data)
		}
	}
	return fmt.Sprint(cell)
}

func cliResultSummary(engine string, result cliResult) string {
	unit := "rows"
	if engine == "mongodb" {
		unit = "results"
		if len(result.Columns) == 1 && result.Columns[0] == "document" {
			unit = "documents"
		}
		if result.RowCount == 1 {
			unit = strings.TrimSuffix(unit, "s")
		}
	}
	return fmt.Sprintf("%d %s · %d ms", result.RowCount, unit, result.DurationMS)
}
