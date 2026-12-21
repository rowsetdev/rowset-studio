package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// cliResultSets collects every result one request returned. Asking for it
// asks the service for its NDJSON stream, which carries each result of a
// batch; the plain JSON answer holds only the first.
type cliResultSets []cliResult

// readFrom fills the sets from a query response: NDJSON frames when the
// statement returned rows, one JSON result when it did not.
func (sets *cliResultSets) readFrom(contentType string, body io.Reader) error {
	if !strings.Contains(contentType, "application/x-ndjson") {
		var result cliResult
		decoder := json.NewDecoder(body)
		decoder.UseNumber()
		if err := decoder.Decode(&result); err != nil {
			return err
		}
		*sets = append(*sets, result)
		return nil
	}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64<<10), 64<<20)
	var current *cliResult
	for scanner.Scan() {
		var frame struct {
			Type         string          `json:"type"`
			Columns      []string        `json:"columns"`
			Rows         json.RawMessage `json:"rows"`
			RowCount     int64           `json:"rowCount"`
			DurationMS   int64           `json:"durationMs"`
			Truncated    bool            `json:"truncated"`
			PolicyNotice string          `json:"policyNotice"`
			Error        string          `json:"error"`
		}
		decoder := json.NewDecoder(strings.NewReader(scanner.Text()))
		decoder.UseNumber()
		if err := decoder.Decode(&frame); err != nil {
			return err
		}
		switch frame.Type {
		case "columns", "result":
			*sets = append(*sets, cliResult{Columns: frame.Columns, Rows: [][]any{}})
			current = &(*sets)[len(*sets)-1]
		case "rows":
			if current == nil {
				return errors.New("Rowset sent rows before their columns")
			}
			var rows [][]any
			decoder := json.NewDecoder(strings.NewReader(string(frame.Rows)))
			decoder.UseNumber()
			if err := decoder.Decode(&rows); err != nil {
				return err
			}
			current.Rows = append(current.Rows, rows...)
		case "complete":
			if current == nil {
				return errors.New("Rowset ended a result it never started")
			}
			current.RowCount, current.DurationMS, current.Truncated = frame.RowCount, frame.DurationMS, frame.Truncated
			current.PolicyNotice, current.Error = frame.PolicyNotice, frame.Error
		}
	}
	return scanner.Err()
}

// runScript runs a script the way Studio's editor does: statement by
// statement (T-SQL batch by batch), stopping at the first that fails. One
// request with the whole script failed on PostgreSQL as soon as two
// statements returned rows, and showed only the first result elsewhere.
// The first result comes back with the others in More; on an error, the
// results of the statements before it come back with it.
func (s *cliSession) runScript(ctx context.Context, path, engine, database, sql string, maxRows int) (cliResult, error) {
	var statements []string
	var err error
	if engine == "cassandra" {
		statements, err = sqlguard.SplitCQLScript(sql)
	} else {
		statements, err = sqlguard.SplitScript(sqlguard.DialectForEngine(engine), sql)
	}
	if err != nil || len(statements) == 0 {
		// The service reports what it cannot read better than a guess here.
		statements = []string{sql}
	}
	var all cliResultSets
	for index, statement := range statements {
		var sets cliResultSets
		body := map[string]any{"sql": statement, "database": database, "maxRows": maxRows}
		if engine == "cassandra" {
			body = map[string]any{"query": statement, "keyspace": database, "limit": maxRows}
		}
		err = s.postCLIQuery(ctx, path, body, &sets)
		for index := range sets {
			set := &sets[index]
			if err == nil && set.Error != "" {
				err = errors.New(set.Error)
			}
			if engine == "cassandra" {
				set.RowCount = max(int64(len(set.Rows)), set.RowsAffected)
			}
		}
		all = append(all, sets...)
		if err != nil {
			if len(statements) > 1 {
				err = fmt.Errorf("statement %d of %d: %w", index+1, len(statements), err)
			}
			break
		}
	}
	if len(all) == 0 {
		return cliResult{}, err
	}
	first := all[0]
	if len(all) > 1 {
		first.More = all[1:]
	}
	return first, err
}

// results lists a result and the ones that followed it.
func (result cliResult) results() []cliResult {
	return append([]cliResult{result}, result.More...)
}
