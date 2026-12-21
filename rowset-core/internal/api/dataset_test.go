//go:build cgo

package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDuckDBDatasetAndParquetRoundTrip(t *testing.T) {
	server, identity := personalServer(t)
	server.config.DBPath = filepath.Join(t.TempDir(), "store.sqlite3")
	server.config.LocalLauncherKey = strings.Repeat("k", 64)
	server.config.LocalOwnerEmail = identity.Email
	handler := server.Handler()
	call := func(path string, body []byte, token string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest("POST", path, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	open := call("/api/local/open", nil, server.config.LocalLauncherKey)
	if open.Code != 200 {
		t.Fatal(open.Code, open.Body.String())
	}
	auth := call("/api/auth/local", open.Body.Bytes(), "")
	var session struct{ AccessToken string }
	if err := json.Unmarshal(auth.Body.Bytes(), &session); err != nil || session.AccessToken == "" {
		t.Fatal(auth.Code, auth.Body.String(), err)
	}
	create := func(name, file string, data []byte) string {
		t.Helper()
		params := url.Values{"name": {name}, "file": {file}}
		response := call("/api/local/datasets?"+params.Encode(), data, session.AccessToken)
		var connection struct{ ID string }
		if err := json.Unmarshal(response.Body.Bytes(), &connection); err != nil || response.Code != 201 || connection.ID == "" {
			t.Fatal(response.Code, response.Body.String(), err)
		}
		return "/api/connections/" + connection.ID
	}
	csv := create("uploaded CSV", "sales.csv", []byte("id,label\n9007199254740993,first\n"))
	query := call(csv+"/query", []byte(`{"sql":"SELECT * FROM data"}`), session.AccessToken)
	if query.Code != 200 || !strings.Contains(query.Body.String(), "9007199254740993") {
		t.Fatal(query.Code, query.Body.String())
	}
	export := call(csv+"/export", []byte(`{"sql":"SELECT id, 12345678901234567890.123456::DECIMAL(38,6) AS amount, label FROM data","format":"parquet"}`), session.AccessToken)
	if export.Code != 200 || export.Header().Get("X-Rowset-Rows") != "1" {
		t.Fatal(export.Code, export.Body.String())
	}
	output := filepath.Join(t.TempDir(), "output.parquet")
	if err := os.WriteFile(output, export.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var id int64
	var amount, label string
	err = db.QueryRow("SELECT id, amount::VARCHAR, label FROM read_parquet(?)", output).Scan(&id, &amount, &label)
	if err != nil || id != 9007199254740993 || amount != "12345678901234567890.123456" || label != "first" {
		t.Fatalf("Parquet values: %d %q %q, %v", id, amount, label, err)
	}
	create("uploaded Parquet", "roundtrip.parquet", export.Body.Bytes())
	create("uploaded JSON", "sales.json", []byte(`[{"id":1,"label":"first"}]`))
}
