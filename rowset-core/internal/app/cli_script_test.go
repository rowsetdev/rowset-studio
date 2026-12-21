package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// scriptServer answers each statement as Rowset's query endpoint would and
// records what the CLI sent.
func scriptServer(t *testing.T, answer func(sql string) (int, string, string)) (*cliSession, *[]string) {
	t.Helper()
	var sent []string
	return &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		var body struct{ SQL string }
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		if r.Header.Get("Accept") != "application/x-ndjson" {
			t.Errorf("query for %q did not ask for every result", body.SQL)
		}
		sent = append(sent, body.SQL)
		status, contentType, text := answer(body.SQL)
		response := shellTestResponse(status, text)
		response.Header = http.Header{"Content-Type": {contentType}}
		return response, nil
	})}}, &sent
}

func TestCLIScriptRunsEachStatementAndKeepsEveryResult(t *testing.T) {
	session, sent := scriptServer(t, func(sql string) (int, string, string) {
		switch sql {
		case "UPDATE t SET a = 1":
			return 200, "application/json", `{"columns":[],"rows":[],"rowCount":0,"rowsAffected":3}`
		case "SELECT 1 AS a":
			return 200, "application/x-ndjson", `{"type":"columns","columns":["a"]}` + "\n" + `{"type":"rows","rows":[[1]]}` + "\n" + `{"type":"complete","rowCount":1,"durationMs":2}` + "\n"
		}
		// A batch with two SELECTs streams two results.
		return 200, "application/x-ndjson", `{"type":"columns","columns":["b"]}` + "\n" + `{"type":"rows","rows":[[2],[3]]}` + "\n" + `{"type":"complete","rowCount":2}` + "\n" +
			`{"type":"result","columns":["c"]}` + "\n" + `{"type":"rows","rows":[["x"]]}` + "\n" + `{"type":"complete","rowCount":1,"truncated":true,"policyNotice":"limited"}` + "\n"
	})
	result, err := session.query(context.Background(), cliConnection{ID: "pg", Engine: "postgres"}, "", "UPDATE t SET a = 1; SELECT 1 AS a;\nSELECT b FROM t", 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(*sent, "|") != "UPDATE t SET a = 1|SELECT 1 AS a|SELECT b FROM t" {
		t.Fatalf("statements sent: %q", *sent)
	}
	sets := result.results()
	if len(sets) != 4 || sets[0].RowsAffected != 3 || sets[1].Columns[0] != "a" || sets[2].RowCount != 2 || len(sets[2].Rows) != 2 || sets[3].Columns[0] != "c" || !sets[3].Truncated || sets[3].PolicyNotice != "limited" {
		t.Fatalf("results: %+v", sets)
	}
}

func TestCLIScriptStopsAtTheFailingStatement(t *testing.T) {
	session, sent := scriptServer(t, func(sql string) (int, string, string) {
		if sql == "SELECT nope" {
			return 400, "application/json", `{"error":{"code":"EXEC_ERROR","message":"column nope does not exist"}}`
		}
		return 200, "application/x-ndjson", `{"type":"columns","columns":["a"]}` + "\n" + `{"type":"rows","rows":[[1]]}` + "\n" + `{"type":"complete","rowCount":1}` + "\n"
	})
	result, err := session.query(context.Background(), cliConnection{ID: "pg", Engine: "postgres"}, "", "SELECT 1; SELECT nope; SELECT 3", 100)
	if err == nil || err.Error() != "statement 2 of 3: column nope does not exist" {
		t.Fatalf("error: %v", err)
	}
	if len(*sent) != 2 || len(result.Columns) != 1 || len(result.More) != 0 {
		t.Fatalf("sent %q, result %+v", *sent, result)
	}
}

func TestCLIScriptSendsTSQLBatchesBetweenGO(t *testing.T) {
	session, sent := scriptServer(t, func(string) (int, string, string) {
		return 200, "application/json", `{"columns":[],"rows":[],"rowCount":0}`
	})
	if _, err := session.query(context.Background(), cliConnection{ID: "ms", Engine: "mssql"}, "", "CREATE TABLE t(a int);\nINSERT t VALUES (1)\nGO\nSELECT * FROM t", 100); err != nil {
		t.Fatal(err)
	}
	if strings.Join(*sent, "|") != "CREATE TABLE t(a int);\nINSERT t VALUES (1)|SELECT * FROM t" {
		t.Fatalf("batches sent: %q", *sent)
	}
}

func TestShellShowsEveryResultOfAScript(t *testing.T) {
	session, _ := scriptServer(t, func(sql string) (int, string, string) {
		return 200, "application/x-ndjson", `{"type":"columns","columns":["v"]}` + "\n" + `{"type":"rows","rows":[["` + strings.Fields(sql)[1] + `"]]}` + "\n" + `{"type":"complete","rowCount":1}` + "\n"
	})
	shell := newShellWorkspace(context.Background(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "a", Engine: "postgres"}, "")
	tab := shell.tabs[0]
	tab.editor.SetValue("SELECT 'first'; SELECT 'second'")
	command := shell.startQuery(tab)
	if command == nil {
		t.Fatal("no query started")
	}
	finished, ok := command().(shellQueryFinished)
	if !ok || !strings.Contains(finished.content, "'first'") || !strings.Contains(finished.content, "'second'") || finished.summary != "2 results" {
		t.Fatalf("shell output: %+v", finished)
	}
}
