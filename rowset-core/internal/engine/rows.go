package engine

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

type Result struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowsAffected int64    `json:"rowsAffected,omitempty"`
	DurationMS   int64    `json:"durationMs"`
	Truncated    bool     `json:"truncated,omitempty"`
}

type RowStream struct {
	rows    *sql.Rows
	columns []string
	types   []string
	origins []domain.ColumnOrigin
	started time.Time
	release func() error
	closed  sync.Once
	// pointers are the scan targets, kept between rows so a large result
	// allocates one slice per row instead of two.
	pointers []any
}

func (s *RowStream) Columns() []string { return append([]string(nil), s.columns...) }

func (s *RowStream) DatabaseTypes() []string { return append([]string(nil), s.types...) }

func (s *RowStream) ColumnOrigins() []domain.ColumnOrigin {
	return append([]domain.ColumnOrigin(nil), s.origins...)
}

func (s *RowStream) DurationMS() int64 { return time.Since(s.started).Milliseconds() }

func (s *RowStream) Close() (result error) {
	s.closed.Do(func() {
		result = s.rows.Close()
		if s.release != nil {
			result = errors.Join(result, s.release())
		}
	})
	return result
}

func (s *RowStream) Next() ([]any, bool, error) {
	values, ok, err := s.NextRaw()
	if ok {
		normalizeValues(values, s.types)
	}
	return values, ok, err
}

// NextRaw returns the next row as the driver scanned it, with binary values
// still as bytes.
func (s *RowStream) NextRaw() ([]any, bool, error) {
	if !s.rows.Next() {
		return nil, false, s.rows.Err()
	}
	values := make([]any, len(s.columns))
	// The scan targets are reused across rows; only the values they point at
	// are new, because the caller keeps those.
	if len(s.pointers) != len(values) {
		s.pointers = make([]any, len(values))
	}
	for index := range values {
		s.pointers[index] = &values[index]
	}
	if err := s.rows.Scan(s.pointers...); err != nil {
		return nil, false, err
	}
	return values, true, nil
}

// NextResultSet moves to the next result a batch produced. One statement
// returns one result; a batch of several SELECTs returns one each, and a
// client that stopped at the first would show only part of what it ran.
// Column names, types and origins are re-read for the new result; origins are
// dropped, because they are resolved from the statement the stream was opened
// with and no longer describe what is being read.
func (s *RowStream) NextResultSet() (bool, error) {
	if !s.rows.NextResultSet() {
		return false, s.rows.Err()
	}
	columns, err := s.rows.Columns()
	if err != nil {
		return false, err
	}
	// A statement that changed rows instead of returning them has no columns
	// of its own; it is not a result to show, so skip past it.
	if len(columns) == 0 {
		return s.NextResultSet()
	}
	types := databaseTypes(s.rows, len(columns))
	s.columns, s.types, s.origins = columns, types, make([]domain.ColumnOrigin, len(columns))
	return true, nil
}

func newRowStream(rows *sql.Rows, columns []string, origins []domain.ColumnOrigin, started time.Time, release func() error) *RowStream {
	types := databaseTypes(rows, len(columns))
	if len(origins) != len(columns) {
		origins = make([]domain.ColumnOrigin, len(columns))
	}
	for index, origin := range origins {
		if origin.DataType != "" {
			types[index] = strings.ToUpper(origin.DataType)
		}
	}
	return &RowStream{rows: rows, columns: columns, types: types, origins: origins, started: started, release: release}
}

func readRows(rows *sql.Rows, maxRows int) (Result, error) {
	columns, err := rows.Columns()
	if err != nil {
		return Result{}, err
	}
	result := Result{Columns: columns, Rows: make([][]any, 0)}
	types := databaseTypes(rows, len(columns))
	// One pointer slice for the whole read: the values have to be fresh per
	// row because the result keeps them, the pointers into them do not.
	pointers := make([]any, len(columns))
	for rows.Next() {
		values := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return Result{}, err
		}
		normalizeValues(values, types)
		if maxRows > 0 && len(result.Rows) >= maxRows {
			result.Truncated = true
			break
		}
		result.Rows = append(result.Rows, values)
	}
	return result, rows.Err()
}

// databaseTypes names the database type of each result column, empty where
// the driver does not know it.
func databaseTypes(rows *sql.Rows, columns int) []string {
	types := make([]string, columns)
	if columnTypes, err := rows.ColumnTypes(); err == nil {
		for index, columnType := range columnTypes[:min(len(columnTypes), columns)] {
			types[index] = strings.ToUpper(columnType.DatabaseTypeName())
		}
	}
	return types
}

// normalizeValues turns driver values into what results, exports and
// generated SQL show: text as strings, binary as \x-prefixed hex, SQL Server
// GUIDs in their usual form, and dates and times as literals every engine
// reads back into the same column type.
func normalizeValues(values []any, types []string) {
	for index, value := range values {
		kind := ""
		if index < len(types) {
			kind = types[index]
		}
		switch v := value.(type) {
		case []byte:
			switch {
			case kind == "UNIQUEIDENTIFIER" && len(v) == 16:
				values[index] = formatGUID(v)
			case !binaryDisplayType(kind) && utf8.Valid(v):
				values[index] = string(v)
			default:
				values[index] = "\\x" + hex.EncodeToString(v)
			}
		case time.Time:
			values[index] = FormatTime(v, kind)
		case float64:
			if special, ok := specialFloat(v); ok {
				values[index] = special
			}
		case fmt.Stringer:
			values[index] = v.String()
		case float32:
			if special, ok := specialFloat(float64(v)); ok {
				values[index] = special
			}
		}
	}
}

// specialFloat names NaN and the infinities, which JSON cannot carry as
// numbers; PostgreSQL reads these names back as the same values.
func specialFloat(value float64) (string, bool) {
	switch {
	case math.IsNaN(value):
		return "NaN", true
	case math.IsInf(value, 1):
		return "Infinity", true
	case math.IsInf(value, -1):
		return "-Infinity", true
	}
	return "", false
}

func binaryDisplayType(kind string) bool {
	if kind == "BIT" {
		return true
	}
	for _, name := range []string{"BINARY", "BYTEA", "BLOB", "IMAGE", "GEOMETRY", "GEOGRAPHY", "HIERARCHYID"} {
		if strings.Contains(kind, name) {
			return true
		}
	}
	return false
}

// formatGUID renders SQL Server's uniqueidentifier bytes, whose first three
// groups are stored little-endian.
func formatGUID(b []byte) string {
	return fmt.Sprintf("%02X%02X%02X%02X-%02X%02X-%02X%02X-%X-%X", b[3], b[2], b[1], b[0], b[5], b[4], b[7], b[6], b[8:10], b[10:16])
}

// FormatTime renders a date or time the way its column type reads it back.
func FormatTime(value time.Time, databaseType string) string {
	switch kind := strings.ToUpper(databaseType); {
	case kind == "DATE":
		return value.Format("2006-01-02")
	case kind == "TIME":
		return value.Format("15:04:05.999999999")
	case strings.Contains(kind, "OFFSET"), kind == "TIMESTAMPTZ", kind == "TIMETZ":
		return value.Format("2006-01-02 15:04:05.999999999-07:00")
	case kind == "":
		return value.Format(time.RFC3339Nano)
	default:
		return value.Format("2006-01-02 15:04:05.999999999")
	}
}

func ReturnsRows(query string) bool {
	if info, err := sqlguard.Parse(query); err == nil {
		if info.Command == sqlguard.Select {
			return true
		}
		if info.Command == sqlguard.Insert || info.Command == sqlguard.Update || info.Command == sqlguard.Delete {
			for _, token := range info.Tokens {
				if token.Depth == 0 && (token.Lower == "returning" || token.Lower == "output") {
					return true
				}
			}
			return false
		}
	}
	query = strings.TrimSpace(strings.TrimLeft(stripLeadingComments(query), "(\ufeff"))
	fields := strings.Fields(strings.ToUpper(query))
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	// CALL runs a procedure whose SELECTs (MySQL, MariaDB) or INOUT
	// parameters (PostgreSQL) come back as results; run as a command, they
	// were read and thrown away.
	case "SELECT", "WITH", "SHOW", "EXPLAIN", "DESCRIBE", "DESC", "PRAGMA", "EXEC", "EXECUTE", "VALUES", "CALL",
		"FROM", "SUMMARIZE", "PIVOT", "PIVOT_WIDER", "UNPIVOT", "PIVOT_LONGER":
		return true
	// MySQL and MariaDB table maintenance answers with a Table/Op/Msg_type/
	// Msg_text row per table; that row is the result (CHECK TABLE reports
	// corruption only there). PostgreSQL's ANALYZE has no TABLE keyword.
	case "ANALYZE", "CHECK", "CHECKSUM", "OPTIMIZE", "REPAIR":
		for _, field := range fields[1:min(len(fields), 4)] {
			if field == "TABLE" || field == "TABLES" {
				return true
			}
		}
		return false
	default:
		return strings.Contains(strings.ToUpper(query), " RETURNING ") || strings.HasSuffix(strings.ToUpper(query), " RETURNING")
	}
}

func returnsRows(query string) bool { return ReturnsRows(query) }

// stripLeadingComments drops -- and /* */ comments before the first word, so
// a script that opens with a note is classified by its statement.
func stripLeadingComments(query string) string {
	for {
		query = strings.TrimLeft(query, " \t\r\n\ufeff")
		switch {
		case strings.HasPrefix(query, "--"):
			end := strings.IndexByte(query, '\n')
			if end < 0 {
				return ""
			}
			query = query[end+1:]
		case strings.HasPrefix(query, "/*"):
			end := strings.Index(query, "*/")
			if end < 0 {
				return ""
			}
			query = query[end+2:]
		default:
			return query
		}
	}
}
