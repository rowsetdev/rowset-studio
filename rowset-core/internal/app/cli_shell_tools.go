package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func shellEngineBadge(engine string) string {
	labels := map[string]string{"postgres": "PG", "mongodb": "MG", "mysql": "MY", "mariadb": "MA", "mssql": "MS", "sqlserver": "MS", "sqlite": "SQ", "duckdb": "DK", "redis": "RD", "valkey": "VK", "elasticsearch": "ES", "clickhouse": "CH", "cockroachdb": "CR", "cassandra": "CS"}
	label := labels[engine]
	if label == "" {
		label = "DB"
	}
	return "[" + label + "]"
}

func (s *shellWorkspace) helpView(height int) []string {
	lines := []string{
		shellBrand.Render("rowsetsh · Help"),
		`\help / F1             Open help; Esc returns to your draft`,
		`\status                Check the saved connection now`,
		`clear / \clear         Clear output; Ctrl+L keeps your draft too`,
		`\d table / \indexes table / \ddl table   Inspect a SQL object`,
		`\export result.csv     Save the last successful result`,
		`                       Also .json (columns + rows) or .txt (table)`,
		`                       Quote paths with spaces; existing files stay intact`,
		"Enter Run · Shift+Enter New line · Alt+Enter on older terminals",
		"Suggestions appear while typing · Tab inserts · Enter runs",
		"Tab Complete · ↑↓ Query history · PgUp/PgDn Scroll output",
		"Ctrl+T New tab · F6 Next tab · Ctrl+W Close tab · Ctrl+G Connections",
		"F4 Databases / schemas / tables / columns · F8 Cancel query",
		"F7 Search history · Ctrl+S Name a query in history · F9 Saved queries",
		"● Online / × Unreachable · ◌ Checking / running · ▲ PROD",
		"Connection checks use the saved connection, every 30s in the active tab.",
		"Exports contain fetched rows only, including any query limit.",
	}
	if len(s.tabs) > 0 {
		var example string
		switch s.tabs[s.active].connection.Engine {
		case "mongodb":
			example = "show dbs · use mydb · show collections · db.orders.getIndexes()"
		case "redis", "valkey":
			example = "SELECT 0 · GET key · SET key value · SCAN 0 MATCH prefix*"
		case "sqlite", "duckdb":
			example = ".tables · SELECT * FROM data; · F4 Browse the database file"
		case "mysql", "mariadb":
			example = "SHOW DATABASES; · USE mydb; · SHOW TABLES; · SELECT * FROM mytable;"
		case "elasticsearch":
			example = "Enter a JSON search object · F4 Browse indices and fields"
		default:
			example = `\l · \c mydb · \dt · SELECT * FROM schema.mytable;`
		}
		lines = append(lines, "", example)
	}
	var wrapped []string
	for _, line := range lines {
		wrapped = append(wrapped, strings.Split(ansi.Hardwrap(line, max(1, s.width), false), "\n")...)
	}
	s.helpOffset = min(s.helpOffset, max(0, len(wrapped)-height))
	return wrapped[s.helpOffset:min(s.helpOffset+height, len(wrapped))]
}

func shellCommandParts(source string) (string, string) {
	source = strings.TrimSpace(source)
	command, argument := source, ""
	if at := strings.IndexAny(source, " \t\r\n"); at >= 0 {
		command, argument = source[:at], source[at+1:]
	}
	return strings.ToLower(strings.TrimSuffix(command, ";")), argument
}

func isShellLocalCommand(source string) bool {
	command, _ := shellCommandParts(source)
	switch command {
	case `\help`, `\?`, `\h`, `\status`, `\export`:
		return true
	case "clear", `\clear`:
		_, argument := shellCommandParts(source)
		return strings.TrimSpace(argument) == ""
	}
	return false
}

func (s *shellWorkspace) shellLocalCommand(tab *shellTab, source string) (tea.Cmd, bool) {
	command, argument := shellCommandParts(source)
	switch command {
	case "clear", `\clear`:
		if strings.TrimSpace(argument) != "" {
			return nil, false
		}
		tab.editor.Reset()
		s.clearShellOutput(tab)
		return nil, true
	case `\help`, `\?`, `\h`:
		tab.editor.Reset()
		s.help = true
		s.helpOffset = 0
		return nil, true
	case `\status`:
		tab.editor.Reset()
		tab.appendShellMessage(shellTranscriptCommand(tab, source))
		cmd := s.checkConnection(tab.connection, true)
		if cmd == nil {
			tab.appendShellMessage(s.statusForConnection(tab.connection, true))
			return nil, true
		}
		return func() tea.Msg {
			msg := cmd().(shellConnectionChecked)
			msg.tab = tab
			return msg
		}, true
	case `\export`:
		path := strings.TrimSpace(argument)
		if path == "" {
			s.notice = `Usage: \export result.csv | result.json | result.txt`
			return nil, true
		}
		if tab.lastResult == nil {
			s.notice = "No result to export. Run a query in this tab first."
			return nil, true
		}
		if path[0] == '"' || path[0] == '\'' {
			if len(path) < 2 || path[len(path)-1] != path[0] {
				s.notice = "Close the quoted filename before exporting."
				return nil, true
			}
			path = path[1 : len(path)-1]
		}
		tab.editor.Reset()
		tab.appendShellMessage(shellTranscriptCommand(tab, source))
		result := tab.lastResult
		s.exporting++
		s.notice = "Writing last successful result…"
		return func() tea.Msg {
			saved, err := exportShellResult(path, result)
			return shellResultExported{tab: tab, path: saved, truncated: result.Truncated, err: err}
		}, true
	}
	return nil, false
}

func (s *shellWorkspace) clearShellOutput(tab *shellTab) {
	tab.transcript = ""
	tab.result.SetContent("")
	tab.result.GotoTop()
	tab.result.SetXOffset(0)
	tab.resultFocus = false
	s.clearCompletion()
}

func (tab *shellTab) appendShellMessage(message string) {
	tab.appendShellText(strings.TrimRight(message, "\n") + "\n\n")
}

const shellScrollbackBytes = 2 << 20

func (tab *shellTab) appendShellText(text string) {
	tab.transcript += text
	// Bound display output; durable query history stays in Core.
	if len(tab.transcript) > shellScrollbackBytes {
		cut := len(tab.transcript) - shellScrollbackBytes
		newline := strings.IndexByte(tab.transcript[cut:], '\n')
		if newline >= 0 && strings.TrimSpace(tab.transcript[cut+newline+1:]) != "" {
			// Copy the retained lines so a large result's backing string can
			// be released even when only its small tail remains on screen.
			tab.transcript = strings.Clone(tab.transcript[cut+newline+1:])
		} else {
			// Keep whole lines and UTF-8/terminal escape boundaries intact.
			// The last line alone exceeds the limit (with or without its
			// trailing newline): say so instead of showing an empty screen.
			tab.transcript = "Output line exceeds the 2 MiB scrollback limit. Use \\export to save results.\n"
		}
	}
	tab.result.SetContent(strings.TrimRight(tab.transcript, "\n"))
	tab.result.GotoBottom()
}

type shellResultExported struct {
	tab       *shellTab
	path      string
	truncated bool
	err       error
}

// Export the captured result, never rerun the original query. Encode before
// creating a file so unsupported formats and encoding errors leave no file.
func exportShellResult(path string, result *cliResult) (string, error) {
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[2:])
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var data bytes.Buffer
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv":
		err = printCLIRows(&data, result.Columns, result.Rows, "csv")
	case ".json":
		encoder := json.NewEncoder(&data)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(result)
	case ".txt":
		err = printCLITable(&data, result.Columns, result.Rows)
	default:
		return "", errors.New("choose a .csv, .json or .txt file")
	}
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return "", errors.New("file already exists; choose another filename")
	}
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data.Bytes())
	err = errors.Join(writeErr, file.Close())
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

type shellConnectionState struct {
	checking bool
	checked  time.Time
	latency  int64
	err      error
}

type shellConnectionTick struct{}
type shellConnectionChecked struct {
	id    string
	state *shellConnectionState
	err   error
	ms    int64
	tab   *shellTab
}

func nextShellConnectionTick() tea.Cmd {
	return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return shellConnectionTick{} })
}

func (s *shellWorkspace) checkActiveConnection(force bool) tea.Cmd {
	if len(s.tabs) == 0 || s.picking {
		return nil
	}
	return s.checkConnection(s.tabs[s.active].connection, force)
}

func (s *shellWorkspace) checkConnection(connection cliConnection, force bool) tea.Cmd {
	if s.session == nil || connection.ID == "" || connection.Engine == "" {
		return nil
	}
	state := s.connectionStates[connection.ID]
	if state != nil && (state.checking || !force && time.Since(state.checked) < 30*time.Second) {
		return nil
	}
	state = &shellConnectionState{checking: true}
	s.connectionStates[connection.ID] = state
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, 12*time.Second)
		defer cancel()
		var response struct {
			OK        bool   `json:"ok"`
			LatencyMS int64  `json:"latencyMs"`
			Error     string `json:"error"`
		}
		err := s.session.sessionRequest(ctx, http.MethodPost, "/connections/"+url.PathEscape(connection.ID)+"/test", nil, &response)
		if err == nil && !response.OK {
			err = errors.New(response.Error)
			if response.Error == "" {
				err = errors.New("connection test failed")
			}
		}
		return shellConnectionChecked{id: connection.ID, state: state, err: err, ms: response.LatencyMS}
	}
}

func (s *shellWorkspace) finishConnectionCheck(msg shellConnectionChecked) {
	if s.connectionStates[msg.id] != msg.state {
		return // Ignore a check started before connections were refreshed.
	}
	msg.state.checking, msg.state.checked = false, time.Now()
	msg.state.err, msg.state.latency = msg.err, msg.ms
	if msg.tab != nil {
		msg.tab.appendShellMessage(s.statusForConnection(msg.tab.connection, true))
	}
}

func (s *shellWorkspace) connectionStatus() string {
	if len(s.tabs) == 0 || s.picking {
		return ""
	}
	return s.statusForConnection(s.tabs[s.active].connection, false)
}

func (s *shellWorkspace) statusForConnection(connection cliConnection, detail bool) string {
	if connection.Engine == "" {
		return "× Connection unavailable"
	}
	state := s.connectionStates[connection.ID]
	if state == nil {
		return shellMuted.Render("○ Connection not checked")
	}
	if state.checking {
		return shellMuted.Render("◌ Checking connection…")
	}
	if state.err != nil {
		status := shellConnectionStyle(cliConnection{Environment: "prod"}).Render("× Unreachable")
		if detail {
			status += " · " + terminalCell(state.err.Error())
		} else {
			status += ` · \status for details`
		}
		return status
	}
	return shellConnectionStyle(cliConnection{Engine: "mongodb"}).Render("● Online") + fmt.Sprintf(" · %d ms · checked %s", state.latency, state.checked.Format("15:04:05"))
}
