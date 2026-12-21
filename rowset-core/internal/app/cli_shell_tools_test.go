package app

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestShellExportPreservesValuesAndResultMetadata(t *testing.T) {
	result := &cliResult{Columns: []string{"name", "value", "note"}, Rows: [][]any{{"Ayşe, Y.", json.Number("9007199254740993"), "line1\nline2"}, {"東京", nil, map[string]any{"active": true}}}, RowCount: 2, Truncated: true}
	directory := t.TempDir()
	for _, extension := range []string{"csv", "json", "txt"} {
		t.Run(extension, func(t *testing.T) {
			path := filepath.Join(directory, "query result."+extension)
			saved, err := exportShellResult(path, result)
			if err != nil || saved != path {
				t.Fatalf("%s: %v", saved, err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "9007199254740993") {
				t.Fatal("numeric precision lost")
			}
			switch extension {
			case "csv":
				rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
				if err != nil || len(rows) != 3 || rows[1][0] != "Ayşe, Y." || rows[1][2] != "line1\nline2" || rows[2][1] != "" {
					t.Fatalf("CSV lost values: %v, %v", rows, err)
				}
			case "json":
				var decoded cliResult
				decoder := json.NewDecoder(strings.NewReader(string(data)))
				decoder.UseNumber()
				if err := decoder.Decode(&decoded); err != nil || !decoded.Truncated || decoded.Rows[1][1] != nil || decoded.RowCount != 2 {
					t.Fatalf("JSON lost metadata: %+v, %v", decoded, err)
				}
			case "txt":
				if !strings.HasPrefix(string(data), "+-") || !strings.Contains(string(data), "NULL") {
					t.Fatal(string(data))
				}
			}
		})
	}
}

func TestShellExportNeverOverwritesAndRejectsUnsupportedFormats(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "existing.csv")
	if err := os.WriteFile(path, []byte("keep this"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := &cliResult{Columns: []string{"answer"}, Rows: [][]any{{42}}}
	if _, err := exportShellResult(path, result); err == nil {
		t.Fatal("existing file overwritten")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep this" {
		t.Fatal("existing file changed")
	}
	for _, path := range []string{filepath.Join(directory, "bad.parquet"), filepath.Join(directory, "missing", "file.csv")} {
		if _, err := exportShellResult(path, result); err == nil {
			t.Fatal("invalid export succeeded")
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed export left a file: %v", err)
		}
	}
}

func TestShellLocalCommandsKeepDraftsAndExportCapturedResultWithoutQuerying(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(*http.Request) (*http.Response, error) {
		t.Error("help and export must not query Core")
		return shellTestResponse(500, "{}"), nil
	})}}
	shell := newShellWorkspace(t.Context(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Engine: "postgres", Name: "DB"}, "")
	tab := shell.tabs[0]
	tab.editor.SetValue("unfinished query")
	shell.Update(tea.KeyMsg{Type: tea.KeyF1})
	if !shell.help || !strings.Contains(ansi.Strip(shell.View()), `\export`) {
		t.Fatal("help not shown")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if shell.help || tab.editor.Value() != "unfinished query" {
		t.Fatal("help lost the draft")
	}
	tab.editor.SetValue(`\help`)
	if cmd := shell.startQuery(tab); cmd != nil || !shell.help || tab.editor.Value() != "" {
		t.Fatal("help command sent to database")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEsc})
	path := filepath.Join(t.TempDir(), "result with spaces.json")
	tab.editor.SetValue(`\export "` + path + `"`)
	if cmd := shell.startQuery(tab); cmd != nil || !strings.Contains(shell.notice, "No result") {
		t.Fatal("export should need a result")
	}
	tab.lastResult = &cliResult{Columns: []string{"old"}, Rows: [][]any{{1}}, Truncated: true}
	cmd := shell.startQuery(tab)
	if cmd == nil {
		t.Fatal("export not started")
	}
	if quit := shell.handleKey(tea.KeyMsg{Type: tea.KeyCtrlQ}); quit != nil || !strings.Contains(shell.notice, "still being written") {
		t.Fatal("shell must finish an export before quitting")
	}
	tab.lastResult = &cliResult{Columns: []string{"new"}, Rows: [][]any{{2}}}
	shell.Update(cmd())
	if shell.exporting != 0 {
		t.Fatal("completed export still blocks quitting")
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"old"`) || strings.Contains(string(data), `"new"`) || !strings.Contains(shell.notice, "truncated") {
		t.Fatalf("export did not use captured result: %s, %s, %v", data, shell.notice, err)
	}
}

func TestShellConnectionChecksThrottleRecoverAndIgnoreStaleResponses(t *testing.T) {
	failing := false
	calls := 0
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/api/connections/db/test" {
			t.Fatalf("unexpected probe: %s %s", r.Method, r.URL)
		}
		if failing {
			return shellTestResponse(200, `{"ok":false,"error":"connection refused"}`), nil
		}
		return shellTestResponse(200, `{"ok":true,"latencyMs":7}`), nil
	})}}
	shell := newShellWorkspace(t.Context(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Name: "DB", Engine: "postgres"}, "")
	cmd := shell.checkActiveConnection(false)
	if cmd == nil || !strings.Contains(ansi.Strip(shell.connectionStatus()), "Checking") || shell.checkActiveConnection(true) != nil {
		t.Fatal("probe should start once")
	}
	shell.Update(cmd())
	if calls != 1 || !strings.Contains(ansi.Strip(shell.connectionStatus()), "Online") || !strings.Contains(shell.connectionStatus(), "7 ms") || shell.checkActiveConnection(false) != nil {
		t.Fatal("successful checks should be cached")
	}
	failing = true
	shell.tabs[0].editor.SetValue(`\status`)
	cmd = shell.startQuery(shell.tabs[0])
	shell.Update(cmd())
	if !strings.Contains(ansi.Strip(shell.connectionStatus()), "Unreachable") || !strings.Contains(shell.tabs[0].transcript, "connection refused") {
		t.Fatal("failure details missing")
	}
	failing = false
	shell.connectionStates["db"].checked = time.Now().Add(-31 * time.Second)
	cmd = shell.checkActiveConnection(false)
	shell.Update(cmd())
	if !strings.Contains(ansi.Strip(shell.connectionStatus()), "Online") {
		t.Fatal("connection did not recover")
	}
	stale := shell.checkActiveConnection(true)()
	shell.connectionStates = make(map[string]*shellConnectionState)
	shell.Update(stale)
	if len(shell.connectionStates) != 0 {
		t.Fatal("stale check survived refresh")
	}
}

func TestShellExportPathsUseShellArgumentsInsteadOfSQLQuotes(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "postgres"}, "")
	tab := shell.tabs[0]
	tab.lastResult = &cliResult{Columns: []string{"answer"}, Rows: [][]any{{42}}}
	path := filepath.Join(t.TempDir(), "O'Brien.csv")
	tab.editor.SetValue(`\export ` + path)
	_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("apostrophe in a filename was treated as an unfinished SQL string")
	}
	shell.Update(cmd())
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	tab.editor.SetValue(`\export "unfinished.csv`)
	_, cmd = shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || !strings.Contains(shell.notice, "Close the quoted filename") || tab.editor.Value() == "" {
		t.Fatal("unclosed filename should stay editable")
	}
	tab.editor.SetValue(`\export result`)
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'.'}})
	if shell.completionRequest != nil || shell.completion != nil {
		t.Fatal("local paths should not request SQL completion")
	}
}

func TestShellQuerySyntaxErrorsKeepConnectionOnlineAndLastResult(t *testing.T) {
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/test") {
			return shellTestResponse(200, `{"ok":true}`), nil
		}
		return shellTestResponse(400, `{"error":{"code":"BAD_QUERY","message":"syntax error"}}`), nil
	})}}
	shell := newShellWorkspace(context.Background(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Engine: "postgres"}, "")
	tab := shell.tabs[0]
	previous := &cliResult{Columns: []string{"previous"}}
	tab.lastResult = previous
	tab.editor.SetValue("invalid sql")
	msg := shell.startQuery(tab)()
	_, check := shell.Update(msg)
	if check == nil {
		t.Fatal("failed query should check reachability")
	}
	shell.Update(check())
	if tab.lastResult != previous || !strings.Contains(ansi.Strip(shell.connectionStatus()), "Online") {
		t.Fatal("SQL error marked connection offline or discarded last result")
	}
}

func TestShellHelpScrollsOnSmallTerminalsWithoutLosingPicker(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.picking = true
	shell.Update(tea.WindowSizeMsg{Width: 42, Height: 14})
	shell.Update(tea.KeyMsg{Type: tea.KeyF1})
	shell.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	view := shell.View()
	if shell.helpOffset == 0 || len(strings.Split(view, "\n")) != 14 {
		t.Fatal("help cannot scroll")
	}
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) > 42 {
			t.Fatal("help wraps outside the terminal")
		}
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if shell.help || !shell.picking {
		t.Fatal("help did not return to connection picker")
	}
}

func TestEmptyShellEnterAdvancesPromptWithoutQueryingEveryEngine(t *testing.T) {
	for _, engine := range []string{"postgres", "mysql", "mongodb", "sqlite", "duckdb", "redis", "elasticsearch"} {
		t.Run(engine, func(t *testing.T) {
			shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
			shell.addTab(cliConnection{Engine: engine}, "")
			tab := shell.tabs[0]
			tab.transcript = "previous output\n"
			for _, empty := range []string{"", "   ", "\n \n"} {
				tab.editor.SetValue(empty)
				before := tab.transcript
				_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
				if cmd == nil || tab.editor.Value() != "" || tab.editor.LineCount() != 1 || tab.transcript != before+shellPrompt(tab)+"\n" || shell.notice != "" || tab.cancel != nil || len(tab.history) != 0 {
					t.Fatal("empty Enter should advance the prompt without a query or history entry")
				}
			}
		})
	}
}

func TestShellClearOnlyRemovesActiveOutputAndKeepsDraftAndResult(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "postgres", Name: "first"}, "")
	shell.addTab(cliConnection{Engine: "postgres", Name: "second"}, "")
	shell.active = 0
	tab := shell.tabs[0]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tab.cancel = cancel
	tab.history = []string{"SELECT 42"}
	previous := &cliResult{Columns: []string{"answer"}, Rows: [][]any{{42}}}
	tab.lastResult = previous
	tab.editor.SetValue("unfinished draft")
	tab.appendShellMessage("old output")
	shell.tabs[1].appendShellMessage("other tab output")
	shell.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if tab.transcript != "" || tab.editor.Value() != "unfinished draft" || tab.lastResult != previous || len(tab.history) != 1 || ctx.Err() != nil {
		t.Fatal("Ctrl+L cleared more than output")
	}
	for _, command := range []string{"clear", `\clear`, "clear;"} {
		tab.appendShellMessage("more output")
		tab.editor.SetValue(command)
		_, cmd := shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd != nil || tab.transcript != "" || tab.editor.Value() != "" || tab.lastResult != previous || ctx.Err() != nil {
			t.Fatal("clear command should be local and leave the query running")
		}
	}
	if !strings.Contains(shell.tabs[1].transcript, "other tab output") {
		t.Fatal("clear affected another tab")
	}
}

func TestShellScrollbackBoundsCommandsAndKeepsLastResult(t *testing.T) {
	for _, source := range []string{"SELECT 1;", "use next_database"} {
		t.Run(source, func(t *testing.T) {
			shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
			shell.addTab(cliConnection{Engine: "postgres", Name: "db"}, "app")
			tab := shell.tabs[0]
			previous := &cliResult{Columns: []string{"answer"}, Rows: [][]any{{42}}}
			tab.lastResult = previous
			tab.appendShellText(strings.Repeat("old output\n", shellScrollbackBytes/11))
			tab.editor.SetValue(source)
			shell.startQuery(tab)
			if tab.cancel != nil {
				defer tab.cancel()
			}
			if len(tab.transcript) > shellScrollbackBytes || !strings.Contains(tab.transcript, source) || tab.lastResult != previous {
				t.Fatal("command bypassed scrollback limit or lost the last result")
			}
			if got := tab.result.TotalLineCount(); got != strings.Count(strings.TrimRight(tab.transcript, "\n"), "\n")+1 {
				t.Fatal("viewport and transcript line counts differ", got)
			}
		})
	}
}

func TestShellScrollbackHandlesOversizedLinesAndRetainsRecentUTF8(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "postgres"}, "")
	tab := shell.tabs[0]
	tab.appendShellText(strings.Repeat("x", shellScrollbackBytes+1))
	if len(tab.transcript) > shellScrollbackBytes || !strings.Contains(tab.transcript, "scrollback limit") {
		t.Fatal("an oversized line escaped the display bound")
	}
	// A result line is normally followed by blank lines; that must not
	// leave an empty screen without the notice.
	tab.appendShellMessage(strings.Repeat("y", shellScrollbackBytes+1))
	if !strings.Contains(tab.transcript, "scrollback limit") {
		t.Fatalf("an oversized line ending in a newline vanished without the notice: %q", tab.transcript)
	}
	tab.appendShellText(strings.Repeat("older row\n", shellScrollbackBytes/10+1) + "İstanbul · 東京\n")
	if len(tab.transcript) > shellScrollbackBytes || !strings.HasSuffix(tab.transcript, "İstanbul · 東京\n") {
		t.Fatal("trimming lost the recent Unicode row")
	}
	shell.clearShellOutput(tab)
	if len(tab.transcript) != 0 || tab.result.TotalLineCount() != 1 {
		t.Fatal("clear retained output")
	}
}

func TestShellFooterUsesBracketedKeyCaps(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "postgres"}, "")
	footer := ansi.Strip(strings.Join(shell.footer(), "\n"))
	for _, shortcut := range []string{"[Enter] Run", "[Ctrl+T] Tab", "[Ctrl+L] Clear", "[Ctrl+Q] Quit"} {
		if !strings.Contains(footer, shortcut) {
			t.Fatalf("missing %s in %s", shortcut, footer)
		}
	}
}
