package app

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"strings"
	"testing"
	"time"
)

func TestShellHighlightPreservesUTF8WrappingAndCursor(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(old)
	source := "SELECT 'İstanbul', 42 -- note\nFROM \"注文\";"
	view := "db> SELECT 'İstanbul', \x1b[7m4\x1b[27m2 -- note\n -> FROM \"注文\";"
	got := shellHighlightEditor(view, source, 4, shellSyntaxColors(source))
	if ansi.Strip(got) != ansi.Strip(view) || !strings.Contains(got, "\x1b[7m") || !strings.Contains(got, "\x1b[27m") {
		t.Fatal("painting changed text or cursor", got)
	}
	for _, color := range []string{"141", "114", "215", "244", "117"} {
		if !strings.Contains(got, "38;5;"+color+"m") {
			t.Fatal("missing syntax color", color)
		}
	}
	wrapped := "db> SELECT 'İstan\n -> bul', 42 -- note\n -> FROM \"注文\";"
	if got := shellHighlightEditor(wrapped, source, 4, shellSyntaxColors(source)); ansi.Strip(got) != ansi.Strip(wrapped) {
		t.Fatal("wrapped rendering changed")
	}
	colors := shellSyntaxColors("SELECT $$FROM 'x' 42$$, 'unfinished")
	if colors[9] != "114" || colors[len(colors)-1] != "114" {
		t.Fatal("unfinished and dollar strings should retain string color")
	}
	lipgloss.SetColorProfile(termenv.Ascii)
	if shellHighlightEditor(view, source, 4, shellSyntaxColors(source)) != view {
		t.Fatal("plain rendering must honor no color")
	}
}

func TestShellAutomaticCompletionRejectsStaleDraftAndIsContextual(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Engine: "postgres"}, "")
	shell.focus()
	tab := shell.tabs[0]
	shell.schemas[shellCatalogKey{"db", ""}] = shellSchemaEntry{schemas: []shellSchema{{Name: "sales", Tables: []shellTable{{Name: "customers", Columns: []shellColumn{{Name: "customer_id"}, {Name: "city"}}}}}}, loaded: time.Now()}
	tab.editor.SetValue("SELECT * FROM cust")
	msg := shellCompletionDue{tab, shellCursorEdit(tab.editor)}
	shell.Update(msg)
	if shell.completion == nil || shell.completion.items[0].label != "sales.customers" {
		t.Fatal("typed table prefix must show table suggestion")
	}
	tab.editor.SetValue("SELECT * FROM sales.customers c WHERE c.ci")
	shell.Update(shellCompletionDue{tab, shellCursorEdit(tab.editor)})
	if shell.completion == nil || shell.completion.items[0].label != "city" {
		t.Fatal("alias must scope columns")
	}
	shell.clearCompletion()
	shell.Update(msg)
	if shell.completion != nil {
		t.Fatal("old debounce response reopened suggestions for a different draft")
	}
	for _, source := range []string{"SELECT 'cust", "SELECT * FROM orders -- cust", "SELECT /* cust"} {
		tab.editor.SetValue(source)
		shell.Update(shellCompletionDue{tab, shellCursorEdit(tab.editor)})
		if shell.completion != nil {
			t.Fatal("must not suggest inside strings or comments", source)
		}
	}
	tab.editor.SetValue("sel")
	shell.Update(shellCompletionDue{tab, shellCursorEdit(tab.editor)})
	if shell.completion == nil {
		t.Fatal("keyword suggestions missing")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyTab})
	if tab.editor.Value() != "SELECT " {
		t.Fatal("Tab must insert keyword", tab.editor.Value())
	}
}

func TestShellSchemaRefreshIgnoresOutOfOrderMetadata(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Engine: "postgres"}, "main")
	key := shellCatalogKey{"db", "main"}
	shell.schemas[key] = shellSchemaEntry{version: 2, loading: true}
	shell.Update(shellSchemaLoaded{key, shellSchemaEntry{version: 1, schemas: []shellSchema{{Name: "obsolete"}}}})
	if !shell.schemas[key].loading || len(shell.schemas[key].schemas) > 0 {
		t.Fatal("old metadata replaced the current refresh")
	}
	shell.Update(shellSchemaLoaded{key, shellSchemaEntry{version: 2, schemas: []shellSchema{{Name: "updated"}}}})
	if shell.schemas[key].schemas[0].Name != "updated" {
		t.Fatal("latest metadata was ignored")
	}
}
