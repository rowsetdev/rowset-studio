package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// A record source gives the import one row of text values at a time.
// encoding/csv's reader already is one; JSON files need their own, because
// what a database exports is rarely a CSV. MongoDB, an HTTP API and a
// previous Rowset export all hand back JSON, and until now that had to be
// turned into a CSV somewhere else before it could be imported.
type recordSource interface {
	Read() ([]string, error)
}

// jsonRecords reads either a JSON array of objects or a stream of objects,
// one per line - the two shapes a database or an API exports. Fields are
// read in the order the caller names, which is the order the mapping in the
// dialog was built from, so a document missing a field still lines up.
type jsonRecords struct {
	decoder *json.Decoder
	fields  []string
	array   bool
	opened  bool
	line    int
}

func newJSONRecords(reader io.Reader, fields []string) *jsonRecords {
	return &jsonRecords{decoder: json.NewDecoder(reader), fields: fields}
}

func (j *jsonRecords) Read() ([]string, error) {
	if !j.opened {
		j.opened = true
		// A leading "[" is an array of documents; anything else is a stream
		// of them. Peeking costs one token and keeps both shapes working
		// without asking which one the file is.
		token, err := j.decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		if err != nil {
			return nil, err
		}
		if delimiter, ok := token.(json.Delim); ok && delimiter == '[' {
			j.array = true
		} else {
			// Not an array: put the token back by starting again is not
			// possible, so the first value is decoded from what was read.
			return nil, fmt.Errorf("a JSON import needs an array of objects, or one object per line")
		}
	}
	if !j.decoder.More() {
		return nil, io.EOF
	}
	j.line++
	var document map[string]json.RawMessage
	if err := j.decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("document %d: %v", j.line, err)
	}
	record := make([]string, len(j.fields))
	for index, field := range j.fields {
		raw, ok := document[field]
		if !ok {
			continue
		}
		record[index] = jsonCellText(raw)
	}
	return record, nil
}

// jsonCellText is the text a JSON value becomes in a column: a string as
// itself, a number or a boolean as it was written, null as the empty value
// the import turns into NULL, and an object or an array as compact JSON, so
// a document column keeps what it held.
func jsonCellText(raw json.RawMessage) string {
	text := string(raw)
	if text == "null" {
		return ""
	}
	if len(text) > 0 && text[0] == '"' {
		if unquoted, err := strconv.Unquote(text); err == nil {
			return unquoted
		}
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return text
}

// ndjsonRecords reads one JSON object per line, the shape mongoexport and
// most log pipelines write.
type ndjsonRecords struct {
	decoder *json.Decoder
	fields  []string
	line    int
}

func newNDJSONRecords(reader io.Reader, fields []string) *ndjsonRecords {
	return &ndjsonRecords{decoder: json.NewDecoder(reader), fields: fields}
}

func (n *ndjsonRecords) Read() ([]string, error) {
	if !n.decoder.More() {
		return nil, io.EOF
	}
	n.line++
	var document map[string]json.RawMessage
	if err := n.decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("document %d: %v", n.line, err)
	}
	record := make([]string, len(n.fields))
	for index, field := range n.fields {
		if raw, ok := document[field]; ok {
			record[index] = jsonCellText(raw)
		}
	}
	return record, nil
}

// jsonSource picks the reader for a file the dialog read as JSON. The
// dialog has already seen the start of the file, so it says which shape it
// is rather than leaving the server to guess at a chunk boundary.
func jsonSource(reader io.Reader, fields []string, array bool) recordSource {
	if array {
		return newJSONRecords(reader, fields)
	}
	return newNDJSONRecords(reader, fields)
}
