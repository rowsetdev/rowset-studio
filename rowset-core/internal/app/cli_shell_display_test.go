package app

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestShellTableBordersAlignUnicodeAndNull(t *testing.T) {
	var result strings.Builder
	if err := printCLIRows(&result, []string{"name", "note"}, [][]any{{"Ayşe", "hello"}, {"東京", nil}}, "table"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(result.String(), "\n"), "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[0], "+") || !strings.Contains(result.String(), "| 東京 | NULL  |") {
		t.Fatal(result.String())
	}
	width := ansi.StringWidth(lines[0])
	for _, line := range lines {
		if ansi.StringWidth(line) != width {
			t.Fatalf("misaligned table: %q", line)
		}
	}
	if terminalCell(`relation "orders" does not exist`) != `relation "orders" does not exist` {
		t.Fatal("error text should keep ordinary quotes")
	}
	if strings.Contains(terminalCell("\x1b[31m"), "\x1b") {
		t.Fatal("terminal control escaped incorrectly")
	}
}

func TestShellPromptAndInputShareOneLine(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Name: "PostgreSQL Lite", Engine: "postgres", Database: "rowset_demo"}, "")
	shell.Init()
	tab := shell.tabs[0]
	tab.editor.SetValue("SELECT 1;")
	view := ansi.Strip(shell.View())
	if !strings.Contains(view, "PostgreSQL Lite [postgres · rowset_demo]> SELECT 1;") {
		t.Fatal(view)
	}
	if strings.Contains(view, "Enter SQL and") {
		t.Fatal("placeholder leaked into prompt")
	}
	if strings.Index(view, "PostgreSQL Lite [postgres · rowset_demo]> SELECT") > 160 {
		t.Fatal("empty transcript should start at the top")
	}
	tab.editor.Reset()
	if !strings.Contains(ansi.Strip(shell.View()), "PostgreSQL Lite [postgres · rowset_demo]>") {
		t.Fatal("empty prompt disappeared")
	}
	tab.editor.SetValue("SELECT 2")
	shell.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	if !strings.Contains(tab.editor.Value(), "\n") {
		t.Fatal("explicit newline should remain in editor")
	}
}

func BenchmarkShellTabViewLargeTranscript(b *testing.B) {
	shell := newShellWorkspace(b.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "postgres", Name: "benchmark"}, "app")
	shell.width, shell.height = 120, 40
	shell.tabs[0].appendShellText(strings.Repeat("customer | Istanbul | 1234567890 | notes about this row\n", 30000))
	shell.tabs[0].editor.SetValue("SELECT * FROM customers;")
	shell.tabView(34)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		shell.tabView(34)
	}
}

func TestExtendedKeyboardPreservesCommonShellShortcuts(t *testing.T) {
	for _, test := range []struct{ input, expected string }{
		{"\x1b[13;2u", "\x1b\r"}, {"\x1b[27;2;13~", "\x1b\r"},
		{"\x1b[13u", "\r"}, {"\x1b[113;5u", "\x11"},
		{"\x1b[99;5u", "\x03"}, {"\x1b[97;2u", "A"},
		{"\x1b[13;2:3u", ""}, {"\x1b[A", "\x1b[A"},
		{"\x1b[bad;2u", "\x1b[bad;2u"}, {"\x1b[27;2;bad~", "\x1b[27;2;bad~"},
		{"\x1b[27;bad;13~", "\x1b[27;bad;13~"},
	} {
		if got := shellKeyboardSequence(test.input); got != test.expected {
			t.Fatalf("%q -> %q, want %q", test.input, got, test.expected)
		}
	}
}

func TestShellInputDoesNotReadAheadOfTerminalConsumer(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "paste")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	text := strings.Repeat("SELECT 1; ", 1000)
	if _, err := file.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	reader := shellInputFile{File: file}
	buffer := make([]byte, 256)
	n, err := reader.Read(buffer)
	if err != nil || string(buffer[:n]) != text[:256] {
		t.Fatalf("first read: %d, %v", n, err)
	}
	position, err := file.Seek(0, io.SeekCurrent)
	if err != nil || position != int64(n) {
		t.Fatalf("read ahead to %d after delivering %d bytes: %v", position, n, err)
	}
	rest, err := io.ReadAll(&reader)
	if err != nil || string(buffer[:n])+string(rest) != text {
		t.Fatal("paste lost bytes", err)
	}
}

func TestShellInputNormalizesSplitKeyboardReportsAndPreservesPaste(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	reader := shellInputFile{File: read}
	buffer := make([]byte, 256)
	for _, step := range []struct{ input, want string }{
		{"\x1b[13;", ""}, {"2u", "\x1b\r"},
		{"\x1b[200~\x1b[13;2u\x1b[201~", "\x1b[200~\x1b[13;2u\x1b[201~"},
		{"\x1b[13;2u", "\x1b\r"},
	} {
		if _, err := write.WriteString(step.input); err != nil {
			t.Fatal(err)
		}
		n, err := reader.Read(buffer)
		if err != nil || string(buffer[:n]) != step.want {
			t.Fatalf("%q became %q, want %q: %v", step.input, buffer[:n], step.want, err)
		}
	}
}

func TestShellPromptCursorBlinksWithoutPlaceholderText(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Name: "Local", Engine: "sqlite"}, "")
	tab := shell.tabs[0]
	if tab.editor.Cursor.Mode() != cursor.CursorBlink || shell.focus() == nil {
		t.Fatal("focused prompt must schedule cursor blinking")
	}
	if tab.editor.Placeholder != "" {
		t.Fatal("cursor must blink over a blank cell, not placeholder text")
	}
}

func TestEmptyPromptActuallyPaintsBlinkingCell(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(old)
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Name: "Demo", Engine: "postgres"}, "app")
	shell.focus()
	tab := shell.tabs[0]
	tab.editor.Cursor.Blink = false
	visible := shell.View()
	tab.editor.Cursor.Blink = true
	hidden := shell.View()
	if visible == hidden || ansi.Strip(visible) != ansi.Strip(hidden) {
		t.Fatal("blank cursor must visibly blink without changing text or layout")
	}
}

func TestEmptyEnterKeepsPromptsAdjacentWithoutViewportPadding(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Name: "PostgreSQL Lite", Engine: "postgres"}, "rowset_demo")
	shell.focus()
	for range 3 {
		shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	}
	lines := strings.Split(ansi.Strip(shell.View()), "\n")
	if !strings.Contains(lines[0], "[PG] PostgreSQL Lite") || !strings.Contains(lines[1], "[1 PostgreSQL Lite]") {
		t.Fatal("connection context missing", lines[:2])
	}
	for i := 2; i < 5; i++ {
		if lines[i] != "PostgreSQL Lite [postgres · rowset_demo]>" {
			t.Fatalf("padded or separated prompt at line %d: %q", i, lines[i])
		}
	}
	if !strings.HasPrefix(lines[5], "PostgreSQL Lite [postgres · rowset_demo]> ") {
		t.Fatal("live prompt did not follow entered prompts", lines[5])
	}
}

func TestPromptUsesSavedLoginAndCurrentDatabase(t *testing.T) {
	var connection cliConnection
	if err := json.Unmarshal([]byte(`{"name":"PostgreSQL Lite","engine":"postgres","database":"initial","connectionUsername":"rowset"}`), &connection); err != nil {
		t.Fatal(err)
	}
	tab := &shellTab{connection: connection, database: "reporting"}
	if got := shellPrompt(tab); got != "PostgreSQL Lite [postgres · rowset@reporting]> " {
		t.Fatal(got)
	}
	tab.database = "analytics"
	if !strings.Contains(shellPrompt(tab), "rowset@analytics") {
		t.Fatal("database switch not reflected")
	}
	tab.connection.Name = strings.Repeat("very long connection ", 8)
	if got := shellPromptWidth(tab, 64); !strings.Contains(got, "rowset@analytics") || ansi.StringWidth(got) > 64 {
		t.Fatal("truncated away the current user/database", got)
	}
	tab.connection = cliConnection{Name: "Local", Engine: "sqlite"}
	tab.database = "/tmp/local.sqlite"
	if got := shellPrompt(tab); got != "Local [sqlite · local.sqlite]> " {
		t.Fatal("file engine must not invent a login", got)
	}
}
