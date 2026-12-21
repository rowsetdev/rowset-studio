package sqlguard

import (
	"regexp"
	"strings"
)

// SplitScript cuts a script into what a client runs one at a time, the way
// Studio's editor does: T-SQL into the batches between GO lines, every other
// dialect into its statements. A batch may hold several statements; SQL
// Server runs it as one and returns a result for each SELECT in it.
func SplitScript(dialect Dialect, sql string) ([]string, error) {
	if dialect == DialectMSSQL {
		return splitBatches(sql)
	}
	return splitStatements(dialect, sql)
}

// splitBatches cuts T-SQL at GO separators. GO separates only on a line of
// its own, optionally with sqlcmd's repeat count and a trailing comment; a
// column or alias named go has something else on its line. The lexer skips
// comments and reads strings whole, so a GO inside either is never seen.
func splitBatches(sql string) ([]string, error) {
	tokens, err := LexDialect(DialectMSSQL, sql)
	if err != nil {
		return nil, err
	}
	var result []string
	start := 0
	add := func(end int) {
		if part := strings.TrimSpace(sql[start:end]); strings.Trim(part, "; \t\r\n") != "" {
			result = append(result, part)
		}
	}
	for _, token := range tokens {
		if token.Quoted || token.Lower != "go" || token.Start < start {
			continue
		}
		lineStart := strings.LastIndexByte(sql[:token.Start], '\n') + 1
		if strings.Trim(sql[lineStart:token.Start], " \t") != "" {
			continue
		}
		lineEnd := len(sql)
		if newline := strings.IndexByte(sql[token.End:], '\n'); newline >= 0 {
			lineEnd = token.End + newline
		}
		rest := strings.TrimSpace(sql[token.End:lineEnd])
		if comment := strings.Index(rest, "--"); comment >= 0 {
			rest = strings.TrimSpace(rest[:comment])
		}
		if strings.Trim(rest, "0123456789") != "" {
			continue
		}
		add(lineStart)
		start = lineEnd
	}
	add(len(sql))
	return result, nil
}

// SplitCQLScript cuts a CQL script into its statements, keeping each
// BEGIN [UNLOGGED|COUNTER] BATCH … APPLY BATCH whole, as Studio's editor does.
func SplitCQLScript(cql string) ([]string, error) {
	pieces, err := splitStatements(DialectGeneric, cql)
	if err != nil {
		return nil, err
	}
	var result []string
	batch := ""
	for _, piece := range pieces {
		if batch == "" && !cqlBatchStart.MatchString(piece) {
			result = append(result, piece)
			continue
		}
		if batch != "" {
			batch += " "
		}
		batch += strings.TrimSpace(piece)
		if !strings.HasSuffix(batch, ";") {
			batch += ";"
		}
		if cqlBatchEnd.MatchString(batch) {
			result, batch = append(result, batch), ""
		}
	}
	if batch != "" {
		result = append(result, batch) // unterminated: the service says why
	}
	return result, nil
}

var (
	cqlBatchStart = regexp.MustCompile(`(?i)^\s*BEGIN\s+(?:(?:UNLOGGED|COUNTER)\s+)?BATCH\b`)
	cqlBatchEnd   = regexp.MustCompile(`(?i)\bAPPLY\s+BATCH\s*;?\s*$`)
)
