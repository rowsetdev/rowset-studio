package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestShellCatalogBrowsesDatabaseAndOpensAnotherTab(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{
		Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/connections/saved/databases":
				return shellTestResponse(200, `{"databases":["main","reporting"]}`), nil
			case "/api/connections/saved/schema":
				if r.URL.Query().Get("database") != "reporting" {
					t.Errorf("unexpected database: %s", r.URL)
				}
				return shellTestResponse(200, `{"schemas":[{"name":"analytics","tables":[{"name":"orders","columns":[{"name":"quantity","dataType":"INTEGER"}]}]}]}`), nil
			default:
				t.Errorf("unexpected path: %s", r.URL)
				return shellTestResponse(404, "{}"), nil
			}
		}),
	}}
	shell := newShellWorkspace(context.Background(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "saved", Name: "Reporting", Database: "main", Engine: "postgres"}, "")
	shell.tabs[0].editor.SetValue("SELECT 1")
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyF4})
	shell.Update(cmd())
	shell.Update(tea.KeyMsg{Type: tea.KeyDown})
	_, cmd = shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	shell.Update(cmd())
	for range 2 {
		shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if view := shell.View(); !strings.Contains(view, "orders") || !strings.Contains(view, "quantity") || !strings.Contains(view, "INTEGER") {
		t.Fatalf("missing table details in view:\n%s", view)
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if len(shell.tabs) != 2 || shell.active != 1 || shell.tabs[1].database != "reporting" ||
		shell.tabs[0].database != "main" || shell.tabs[0].editor.Value() != "SELECT 1" {
		t.Fatal("opening a database changed the original tab")
	}
	if shell.tabs[1].editor.Value() != `SELECT * FROM "analytics"."orders" LIMIT 100;` || shell.tabs[1].cancel != nil {
		t.Fatal("selected table should open a query draft without running it")
	}
}

func TestShellCompletesTablesAndColumnsAtCursor(t *testing.T) {
	schemas := []shellSchema{{Name: "analytics", Tables: []shellTable{
		{Name: "orders", Columns: []shellColumn{{Name: "amount", DataType: "NUMERIC"}}},
	}}}
	for _, test := range []struct {
		name, source, left, insert, want string
	}{
		{"table", "SELECT * FROM ord", "", `"analytics"."orders"`, `SELECT * FROM "analytics"."orders"`},
		{"schema dot", "SELECT * FROM analytics.or", "", `"orders"`, `SELECT * FROM analytics."orders"`},
		{"table dot", "SELECT orders.am", "", `"amount"`, `SELECT orders."amount"`},
		{"alias before FROM", "SELECT o.amdraft FROM analytics.orders AS o", "draft FROM analytics.orders AS o", `"amount"`, `SELECT o."amount" FROM analytics.orders AS o`},
		{"open expression", "SELECT * FROM analytics.orders o WHERE abs(o.am", "", `"amount"`, `SELECT * FROM analytics.orders o WHERE abs(o."amount"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			shell := newShellWorkspace(context.Background(), nil, nil, "table", 100)
			shell.addTab(cliConnection{Engine: "postgres"}, "")
			tab := shell.tabs[0]
			shell.Init()
			tab.editor.SetValue(test.source)
			tab.editor.SetCursor(len([]rune(strings.TrimSuffix(test.source, test.left))))
			edit := shellCursorEdit(tab.editor)
			items := shellSQLSuggestions("postgres", schemas, edit)
			if len(items) != 1 || items[0].insert != test.insert {
				t.Fatalf("suggestions for %q at %d: %#v", test.source, edit.offset, items)
			}
			applyShellSuggestion(tab, edit, items[0])
			if value := tab.editor.Value(); value != test.want {
				t.Fatalf("editor: %q, want %q", value, test.want)
			}
		})
	}
}
