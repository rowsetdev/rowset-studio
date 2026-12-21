package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestShellSaveQueryRejectsRepeatedEnterAndAllowsRetry(t *testing.T) {
	shell := newShellWorkspace(context.Background(), nil, nil, "table", 100)
	shell.history = &shellHistoryView{naming: true, namingSQL: "SELECT 1"}
	shell.history.filter.SetValue("My query")
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	if shell.handleNamingKey(enter) == nil {
		t.Fatal("first Enter should save")
	}
	if shell.handleNamingKey(enter) != nil {
		t.Fatal("repeated Enter must not save twice")
	}
	shell.finishQuerySaved(shellQuerySaved{view: shell.history, err: errors.New("offline")})
	if shell.handleNamingKey(enter) == nil {
		t.Fatal("failed saves should be retryable")
	}
	shell.finishQuerySaved(shellQuerySaved{view: shell.history, name: "My query"})
	if shell.history.naming || shell.history.saving {
		t.Fatal("successful save should finish naming")
	}
}

func TestShellHistorySearchSwitchesConnectionAndKeepsCurrentDraft(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{
		Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/connections/b/history" || r.URL.Query().Get("q") != "invoice" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			}
			return shellTestResponse(200, `{"history":[{"id":"query","sql":"SELECT invoice_id\nFROM invoices","status":"success"}]}`), nil
		}),
	}}
	first := cliConnection{ID: "a", Name: "Warehouse", Engine: "postgres", Database: "reports"}
	second := cliConnection{ID: "b", Name: "Billing", Engine: "postgres", Database: "ledger"}
	shell := newShellWorkspace(context.Background(), session, []cliConnection{first, second}, "table", 100)
	shell.addTab(first, "")
	shell.tabs[0].editor.SetValue("SELECT 'unsent'")
	shell.openHistory()
	if shell.history.connection.ID != "a" {
		t.Fatal("history should start on the active connection")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	shell.Update(tea.KeyMsg{Type: tea.KeyDown})
	shell.history.search = "invoice"
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	shell.Update(cmd())
	if view := shell.View(); !strings.Contains(view, "Billing") || !strings.Contains(view, "FROM invoices") {
		t.Fatalf("missing selected connection or preview: %s", view)
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if shell.history != nil || len(shell.tabs) != 2 || shell.active != 1 ||
		shell.tabs[0].editor.Value() != "SELECT 'unsent'" || shell.tabs[1].editor.Value() != "SELECT invoice_id\nFROM invoices" ||
		shell.tabs[1].connection.ID != "b" || shell.tabs[1].database != "ledger" || shell.tabs[1].cancel != nil {
		t.Fatal("history should open a query draft in the right connection without executing or replacing the old draft")
	}
}

func TestShellRecallLoadsPersistedHistoryAndReturnsToDraft(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{
		Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/api/connections/saved/history" {
				t.Errorf("unexpected path: %s", r.URL.Path)
			}
			return shellTestResponse(200, `{"history":[{"sql":"SELECT 'previous run'"}]}`), nil
		}),
	}}
	shell := newShellWorkspace(context.Background(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "saved", Name: "DB", Engine: "sqlite"}, "")
	tab := shell.tabs[0]
	tab.editor.SetValue("unsent draft")
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyUp, Alt: true})
	if cmd == nil {
		t.Fatal("expected a persisted history lookup")
	}
	shell.Update(cmd())
	if tab.editor.Value() != "SELECT 'previous run'" {
		t.Fatal("saved history was not recalled")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyDown, Alt: true})
	if tab.editor.Value() != "unsent draft" {
		t.Fatal("history navigation lost the original draft")
	}
}
