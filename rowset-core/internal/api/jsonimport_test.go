package api

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func readAll(t *testing.T, source recordSource) [][]string {
	t.Helper()
	var records [][]string
	for {
		record, err := source.Read()
		if errors.Is(err, io.EOF) {
			return records
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		records = append(records, append([]string(nil), record...))
	}
}

func TestAnArrayOfDocumentsIsReadInTheMappedOrder(t *testing.T) {
	text := `[{"name":"Ada","id":1},{"id":2,"name":"Grace"}]`
	records := readAll(t, jsonSource(strings.NewReader(text), []string{"id", "name"}, true))
	if len(records) != 2 {
		t.Fatalf("read %d documents", len(records))
	}
	// The fields are read by name, so the order they were written in does
	// not change which column they land in.
	if records[0][0] != "1" || records[0][1] != "Ada" || records[1][0] != "2" || records[1][1] != "Grace" {
		t.Fatalf("records are %v", records)
	}
}

func TestOneDocumentPerLineIsRead(t *testing.T) {
	text := "{\"id\":1,\"paid\":true}\n{\"id\":2,\"paid\":false}\n"
	records := readAll(t, jsonSource(strings.NewReader(text), []string{"id", "paid"}, false))
	if len(records) != 2 || records[0][1] != "true" || records[1][1] != "false" {
		t.Fatalf("records are %v", records)
	}
}

func TestAMissingFieldLeavesTheColumnEmpty(t *testing.T) {
	// The import turns an empty value into NULL when asked to, so a document
	// that does not carry a field must not shift the ones that follow it.
	records := readAll(t, jsonSource(strings.NewReader(`[{"id":1},{"id":2,"note":"late"}]`), []string{"id", "note"}, true))
	if records[0][1] != "" || records[1][1] != "late" {
		t.Fatalf("records are %v", records)
	}
}

func TestNullBecomesTheEmptyValue(t *testing.T) {
	records := readAll(t, jsonSource(strings.NewReader(`[{"note":null}]`), []string{"note"}, true))
	if records[0][0] != "" {
		t.Fatalf("null read as %q", records[0][0])
	}
}

func TestANestedValueKeepsItsJSON(t *testing.T) {
	// A document column is the reason to import JSON at all; flattening it
	// to Go's map printing would lose the shape.
	records := readAll(t, jsonSource(strings.NewReader(`[{"tags":["a","b"],"meta":{"k":1}}]`), []string{"tags", "meta"}, true))
	if records[0][0] != `["a","b"]` || records[0][1] != `{"k":1}` {
		t.Fatalf("records are %v", records)
	}
}

func TestAStringKeepsItsEscapes(t *testing.T) {
	records := readAll(t, jsonSource(strings.NewReader(`[{"name":"O'Hare\n\"x\""}]`), []string{"name"}, true))
	if records[0][0] != "O'Hare\n\"x\"" {
		t.Fatalf("name read as %q", records[0][0])
	}
}

func TestABrokenDocumentNamesWhichOne(t *testing.T) {
	source := jsonSource(strings.NewReader("{\"id\":1}\n{\"id\":}\n"), []string{"id"}, false)
	if _, err := source.Read(); err != nil {
		t.Fatalf("first document: %v", err)
	}
	_, err := source.Read()
	if err == nil || !strings.Contains(err.Error(), "document 2") {
		t.Fatalf("the error does not say which document: %v", err)
	}
}

func TestAnEmptyFileReadsAsNoRows(t *testing.T) {
	if records := readAll(t, jsonSource(strings.NewReader(""), []string{"id"}, false)); len(records) != 0 {
		t.Fatalf("read %v from an empty file", records)
	}
	if records := readAll(t, jsonSource(strings.NewReader("[]"), []string{"id"}, true)); len(records) != 0 {
		t.Fatalf("read %v from an empty array", records)
	}
}

func TestTheImportSourceRefusesWhatItCannotRead(t *testing.T) {
	if _, err := importSource(strings.NewReader(""), importInput{Format: "parquet"}, ','); err == nil {
		t.Fatal("an unknown format was accepted")
	}
	if _, err := importSource(strings.NewReader(""), importInput{Format: "json"}, ','); err == nil {
		t.Fatal("a JSON import with no fields was accepted")
	}
	if _, err := importSource(strings.NewReader(""), importInput{}, ','); err != nil {
		t.Fatalf("a CSV import was refused: %v", err)
	}
}
