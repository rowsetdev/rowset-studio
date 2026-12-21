package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

type shellTab struct {
	syntaxEngine   string
	syntaxSource   string
	syntaxColors   []string
	transcript     string
	id             string
	connection     cliConnection
	database       string
	editor         textarea.Model
	result         viewport.Model
	resultFocus    bool
	summary        string
	cancel         context.CancelFunc
	marker         string
	history        []string
	historyIndex   int
	historyDraft   string
	historyLoaded  bool
	historyLoading bool
	lastResult     *cliResult
}

type shellWorkspace struct {
	mongoFields map[shellMongoFieldKey][]string
	ctx         context.Context
	session     *cliSession
	connections []cliConnection
	format      string
	maxRows     int
	width       int
	height      int

	tabs              []*shellTab
	active            int
	notice            string
	askingQuit        bool
	picking           bool
	newTab            bool
	filter            textinput.Model
	choice            int
	catalog           *shellCatalogBrowser
	history           *shellHistoryView
	schemas           map[shellCatalogKey]shellSchemaEntry
	completion        *shellCompletion
	completionRequest *shellCompletionRequest
	workspaceSaver    *shellWorkspaceSaver
	workspaceVersion  int
	workspaceDirty    bool
	workspaceSaving   bool
	workspaceError    error
	workspaceRetryAt  time.Time
	quitting          bool
	quitSaveFailed    bool
	exitUnsaved       bool
	help              bool
	helpOffset        int
	exporting         int
	connectionStates  map[string]*shellConnectionState
}

type shellQueryFinished struct {
	schemaKey *shellCatalogKey
	tab       *shellTab
	content   string
	summary   string
	marker    string
	result    *cliResult
}

type shellConnectionsLoaded struct {
	connections []cliConnection
	err         error
}

var (
	shellBrand  = lipgloss.NewStyle().Foreground(lipgloss.Color("208")).Bold(true)
	shellAccent = lipgloss.NewStyle().Foreground(lipgloss.Color("45")).Bold(true)
	shellMuted  = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "240", Dark: "250"})
	shellKeyCap = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "238", Dark: "252"}).Bold(true)
)

func runShell(session *cliSession, connections []cliConnection, selector, database, format string, maxRows int) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shell := newShellWorkspace(ctx, session, connections, format, maxRows)
	loadCtx, stopLoading := context.WithTimeout(ctx, 8*time.Second)
	snapshot, err := session.shellWorkspace(loadCtx)
	stopLoading()
	if err != nil {
		return fmt.Errorf("could not restore the shell workspace: %w", err)
	}
	shell.restoreWorkspace(snapshot)
	if selector != "" {
		connection, err := selectCLIConnection(connections, selector)
		if err != nil {
			return err
		}
		if database == "" {
			database = connection.Database
		}
		existing := -1
		for i, tab := range shell.tabs {
			if tab.connection.ID == connection.ID && tab.database == database {
				existing = i
				if i == shell.active {
					break
				}
			}
		}
		if existing >= 0 {
			shell.active = existing
			shell.workspaceDirty = true
		} else {
			shell.addTab(connection, database)
		}
	}
	// Kitty's disambiguation mode lets terminals such as Ghostty distinguish
	// Shift+Enter from Enter. Legacy terminals retain Alt+Enter as well.
	fmt.Fprint(os.Stdout, "\x1b[>1u")
	defer fmt.Fprint(os.Stdout, "\x1b[<u")
	_, runErr := tea.NewProgram(shell, tea.WithAltScreen(), tea.WithContext(ctx),
		tea.WithInput(&shellInputFile{File: os.Stdin})).Run()
	cancel()
	if shell.exitUnsaved {
		return runErr
	}
	flushCtx, stopFlushing := context.WithTimeout(context.Background(), 8*time.Second)
	defer stopFlushing()
	saveErr := shell.workspaceSaver.save(flushCtx, shell.workspaceVersion+1, shell.workspaceDocument())
	if saveErr != nil {
		saveErr = fmt.Errorf("could not save the shell workspace: %w", saveErr)
	}
	return errors.Join(runErr, saveErr)
}

func newShellWorkspace(ctx context.Context, session *cliSession, connections []cliConnection, format string, maxRows int) *shellWorkspace {
	filter := textinput.New()
	filter.Placeholder = "Filter by name, alias, engine or database"
	return &shellWorkspace{
		ctx: ctx, session: session, connections: connections, format: format,
		maxRows: maxRows, width: 80, height: 24, filter: filter,
		schemas:          make(map[shellCatalogKey]shellSchemaEntry),
		connectionStates: make(map[string]*shellConnectionState),
	}
}

func (s *shellWorkspace) Init() tea.Cmd {
	var status tea.Cmd
	if s.session != nil {
		status = tea.Batch(nextShellConnectionTick(), s.checkActiveConnection(false))
	}
	if s.workspaceSaver != nil {
		return tea.Batch(s.focus(), nextShellWorkspaceTick(), status)
	}
	return tea.Batch(s.focus(), status)
}

func (s *shellWorkspace) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width, s.height = max(1, msg.Width), max(1, msg.Height)
	case shellConnectionsLoaded:
		if msg.err != nil {
			s.notice = "Could not refresh connections: " + terminalCell(msg.err.Error())
		} else {
			s.connections = msg.connections
			s.connectionStates = make(map[string]*shellConnectionState)
			for _, tab := range s.tabs {
				if connection, ok := s.connectionByID(tab.connection.ID); ok {
					tab.connection = connection
				}
			}
			s.choice = 0
			s.notice = ""
			s.workspaceDirty = true
		}
	case shellDatabasesLoaded:
		selected := msg.browser.tab.database
		if msg.browser.choice >= 0 && msg.browser.choice < len(msg.browser.databases) {
			selected = msg.browser.databases[msg.browser.choice]
		}
		msg.browser.databases, msg.browser.err, msg.browser.loading = msg.databases, msg.err, false
		msg.browser.choice = max(0, slices.Index(msg.databases, selected))
		if msg.browser.filter.Value() != "" {
			msg.browser.choice = 0
		}
	case shellCatalogIndexesLoaded:
		if s.catalog == msg.browser && msg.browser.table != nil && msg.browser.database == msg.database && msg.browser.table.Name == msg.tableName && msg.browser.indexesVersion == msg.version {
			msg.browser.mongoIndexes, msg.browser.indexesError = msg.items, msg.err
			msg.browser.indexesLoaded, msg.browser.indexesLoading = true, false
		}
	case shellCompletionDue:
		if !s.picking && s.catalog == nil && s.history == nil && !s.help && len(s.tabs) > 0 && s.tabs[s.active] == msg.tab && !msg.tab.resultFocus && shellCursorEdit(msg.tab.editor) == msg.edit {
			return s, s.requestCompletion(msg.tab, false)
		}
	case shellSchemaLoaded:
		if current := s.schemas[msg.key]; msg.entry.version != current.version {
			return s, nil
		}
		s.schemas[msg.key] = msg.entry
		s.refreshCatalogObject(msg.key, msg.entry)
		if s.completionRequest != nil {
			s.workspaceDirty = true
		}
		s.finishCompletion(msg.key)
	case shellHistoryLoaded:
		if s.history == msg.view && msg.version == msg.view.version {
			msg.view.items, msg.view.err, msg.view.loading, msg.view.cancel = msg.items, msg.err, false, nil
		}
	case shellHistoryRecalled:
		s.finishHistoryRecall(msg)
	case shellQuerySaved:
		s.finishQuerySaved(msg)
	case shellWorkspaceTick:
		var save tea.Cmd
		if !s.quitting && !time.Now().Before(s.workspaceRetryAt) {
			save = s.saveWorkspace()
		}
		return s, tea.Batch(nextShellWorkspaceTick(), save)
	case shellWorkspaceSaved:
		s.workspaceSaving = false
		s.workspaceError = msg.err
		if msg.err != nil {
			s.workspaceDirty = true
			s.workspaceRetryAt = time.Now().Add(3 * time.Second)
			s.quitSaveFailed, s.quitting = s.quitSaveFailed || s.quitting, false
		} else {
			s.quitSaveFailed = false
			if s.quitting {
				if s.workspaceDirty {
					return s, s.saveWorkspace()
				}
				return s, tea.Quit
			}
		}
	case shellConnectionTick:
		return s, tea.Batch(nextShellConnectionTick(), s.checkActiveConnection(false))
	case shellConnectionChecked:
		s.finishConnectionCheck(msg)
	case shellResultExported:
		s.exporting = max(0, s.exporting-1)
		if msg.err != nil {
			s.notice = "Export failed: " + terminalCell(msg.err.Error())
		} else {
			s.notice = "Saved last successful result to " + terminalCell(msg.path)
			if msg.truncated {
				s.notice += " · returned rows only (truncated)"
			}
		}
		msg.tab.appendShellMessage(s.notice)
	case shellQueryFinished:
		msg.tab.cancel()
		msg.tab.cancel = nil
		msg.tab.marker, msg.tab.summary = msg.marker, msg.summary
		if msg.result != nil {
			msg.tab.lastResult = msg.result
			s.rememberMongoFields(msg.tab, *msg.result)
		}
		msg.tab.appendShellMessage(msg.content + "\n" + msg.summary)
		msg.tab.result.SetXOffset(0)
		state := s.connectionStates[msg.tab.connection.ID]
		var check tea.Cmd
		if msg.marker == "err" || msg.result != nil && state != nil && state.err != nil {
			check = s.checkConnection(msg.tab.connection, true)
		}
		if msg.schemaKey != nil {
			return s, tea.Batch(check, s.loadSchema(*msg.schemaKey, true))
		}
		return s, check
	case tea.KeyMsg:
		if s.quitting {
			return s, nil
		}
		if msg.String() != "ctrl+q" && msg.String() != "ctrl+c" {
			s.askingQuit = false
			s.quitSaveFailed = false
			s.notice = ""
		}
		s.workspaceDirty = true
		cmd := s.handleKey(msg)
		return s, cmd
	default:
		if s.help {
			return s, nil
		}
		if !s.picking && s.catalog == nil && s.history == nil && !s.tabs[s.active].resultFocus {
			tab := s.tabs[s.active]
			before := tab.editor.Length()
			cmd := s.updateFocus(msg)
			s.workspaceDirty = s.workspaceDirty || before != tab.editor.Length()
			return s, cmd
		}
		return s, s.updateFocus(msg)
	}
	return s, nil
}

func (s *shellWorkspace) handleKey(msg tea.KeyMsg) tea.Cmd {
	if msg.String() == "f1" {
		s.help = !s.help
		s.helpOffset = 0
		return nil
	}
	if s.help && msg.String() != "ctrl+q" {
		switch msg.String() {
		case "pgdown":
			s.helpOffset += max(1, s.height-6)
		case "pgup":
			s.helpOffset = max(0, s.helpOffset-max(1, s.height-6))
		case "down":
			s.helpOffset++
		case "up":
			s.helpOffset = max(0, s.helpOffset-1)
		}
		if msg.String() == "esc" || msg.String() == "enter" {
			s.help = false
			return s.focus()
		}
		return nil
	}
	switch msg.String() {
	case "ctrl+q":
		if s.exporting > 0 {
			s.notice = "An export is still being written. Wait for it to finish before quitting."
			return nil
		}
		if s.quitSaveFailed {
			s.exitUnsaved = true
			return tea.Quit
		}
		if s.runningCount() > 0 && !s.askingQuit {
			s.askingQuit = true
			s.notice = "Queries are running. Press Ctrl+Q again to cancel them and quit."
			return nil
		}
		if s.workspaceSaver != nil {
			s.quitting = true
			return s.saveWorkspace()
		}
		return tea.Quit
	case "f7":
		if s.history != nil && s.history.naming {
			break
		}
		return s.openHistory()
	case "f9":
		if s.history != nil && s.history.naming {
			break
		}
		return s.openSavedQueries()
	case "ctrl+g":
		if s.history != nil {
			return s.handleHistoryKey(msg)
		}
		return s.openPicker(false)
	case "ctrl+t":
		return s.openPicker(true)
	case "f6", "alt+right":
		return s.cycle(1)
	case "alt+left":
		return s.cycle(-1)
	case "ctrl+b":
		if len(s.tabs) < 2 {
			return s.openPicker(true)
		}
		return s.cycle(1)
	case "ctrl+w":
		return s.closeTab()
	case "ctrl+c", "f8":
		if len(s.tabs) > 0 {
			tab := s.tabs[s.active]
			if tab.cancel != nil {
				tab.cancel()
				tab.summary = "Cancelling…"
				return nil
			}
		}
		if s.history == nil && !s.picking && s.catalog == nil && len(s.tabs) > 0 {
			s.tabs[s.active].editor.Reset()
			s.clearCompletion()
			s.notice = "Input cleared"
		}
		return nil
	}
	if s.history != nil {
		return s.handleHistoryKey(msg)
	}
	if s.picking {
		return s.handlePickerKey(msg)
	}
	if s.catalog != nil {
		return s.handleCatalogInput(msg)
	}
	tab := s.tabs[s.active]
	if s.completion != nil {
		menu := s.completion
		switch msg.String() {
		case "esc":
			s.clearCompletion()
			return nil
		case "up":
			menu.index = max(0, menu.index-1)
			return nil
		case "down":
			menu.index = min(len(menu.items)-1, menu.index+1)
			return nil
		case "tab":
			applyShellSuggestion(tab, menu.edit, menu.items[menu.index])
			s.clearCompletion()
			return shellScheduleCompletion(tab)
		}
	}
	switch msg.String() {
	case "enter":
		if tab.resultFocus {
			tab.resultFocus = false
			return s.focus()
		}
		s.clearCompletion()
		if strings.TrimSpace(tab.editor.Value()) == "" {
			tab.editor.Reset()
			tab.appendShellText(shellPrompt(tab) + "\n")
			return s.focus()
		}
		if isShellLocalCommand(tab.editor.Value()) || shellInputComplete(tab.connection.Engine, tab.editor.Value()) {
			return s.startQuery(tab)
		}
		return s.updateFocus(msg)
	case "shift+enter", "alt+enter":
		s.clearCompletion()
		return s.updateFocus(tea.KeyMsg{Type: tea.KeyEnter})
	case "up", "down":
		if !tab.resultFocus && tab.editor.LineCount() == 1 {
			s.clearCompletion()
			return s.recallHistory(tab, msg.String() == "up")
		}
	case "f4":
		if tab.connection.Engine == "" {
			s.notice = "This saved connection is unavailable. Use Ctrl+G to open another connection."
			return nil
		}
		return s.openCatalog(tab)
	case "ctrl+r":
		s.clearCompletion()
		return s.startQuery(tab)
	case "ctrl+l":
		s.clearShellOutput(tab)
		return s.focus()
	case "ctrl+o":
		s.clearCompletion()
		tab.resultFocus = !tab.resultFocus
		return s.focus()
	case "pgup", "pgdown":
		var cmd tea.Cmd
		tab.result, cmd = tab.result.Update(msg)
		return cmd
	case "alt+up", "alt+down":
		if !tab.resultFocus {
			s.clearCompletion()
			return s.recallHistory(tab, msg.String() == "alt+up")
		}
	case "tab":
		if !tab.resultFocus {
			if strings.HasPrefix(strings.TrimSpace(tab.editor.Value()), `\`) {
				return nil
			}
			if tab.completeKeyword() {
				return nil
			}
			return s.requestCompletion(tab, true)
		}
	case "esc":
		s.clearCompletion()
	}
	cmd := s.updateFocus(msg)
	if !tab.resultFocus {
		if strings.HasPrefix(strings.TrimSpace(tab.editor.Value()), `\`) {
			s.clearCompletion()
			return cmd
		}
		if !msg.Paste && (msg.Type == tea.KeyRunes || msg.Type == tea.KeyBackspace || msg.Type == tea.KeyDelete) {
			s.clearCompletion()
			return tea.Batch(cmd, shellScheduleCompletion(tab))
		} else if s.completion != nil || s.completionRequest != nil && !s.completionRequest.insert {
			return tea.Batch(cmd, s.requestCompletion(tab, false))
		}
	}
	return cmd
}

func (s *shellWorkspace) handlePickerKey(msg tea.KeyMsg) tea.Cmd {
	choices := s.filteredConnections()
	switch msg.String() {
	case "esc":
		if len(s.tabs) > 0 {
			s.picking = false
			return s.focus()
		}
	case "up":
		s.choice = max(0, s.choice-1)
	case "down":
		s.choice = min(max(0, len(choices)-1), s.choice+1)
	case "enter":
		if len(choices) == 0 {
			return nil
		}
		connection := choices[s.choice]
		if !s.newTab {
			for i, tab := range s.tabs {
				if tab.connection.ID == connection.ID {
					return s.selectTab(i)
				}
			}
		}
		s.addTab(connection, "")
		return tea.Batch(s.focus(), s.checkActiveConnection(false))
	case "ctrl+u":
		s.notice = "Refreshing saved connections…"
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancel()
			connections, err := s.session.connections(ctx)
			return shellConnectionsLoaded{connections, err}
		}
	default:
		old := s.filter.Value()
		cmd := s.updateFocus(msg)
		if old != s.filter.Value() {
			s.choice = 0
		}
		return cmd
	}
	return nil
}

func (s *shellWorkspace) filteredConnections() []cliConnection {
	return filterShellConnections(s.connections, s.filter.Value())
}

func filterShellConnections(connections []cliConnection, filter string) []cliConnection {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return connections
	}
	matches := make([]cliConnection, 0, len(connections))
	for _, connection := range connections {
		info := connection.Name + " " + connection.Alias + " " + connection.Engine + " " + connection.Database
		if strings.Contains(strings.ToLower(info), filter) {
			matches = append(matches, connection)
		}
	}
	return matches
}

func (s *shellWorkspace) openPicker(newTab bool) tea.Cmd {
	s.clearHistory()
	s.catalog = nil
	s.clearCompletion()
	s.picking, s.newTab, s.choice = true, newTab, 0
	s.filter.Reset()
	return s.focus()
}

func (s *shellWorkspace) focus() tea.Cmd {
	s.filter.Blur()
	for _, tab := range s.tabs {
		tab.editor.Blur()
	}
	if s.history != nil {
		return s.history.filter.Focus()
	}
	if s.picking {
		return s.filter.Focus()
	}
	if s.catalog != nil {
		if s.catalog.searching {
			return s.catalog.filter.Focus()
		}
		return nil
	}
	tab := s.tabs[s.active]
	if !tab.resultFocus {
		return tab.editor.Focus()
	}
	return nil
}

func (s *shellWorkspace) updateFocus(msg tea.Msg) tea.Cmd {
	if s.history != nil {
		return s.updateHistoryInput(msg)
	}
	var cmd tea.Cmd
	if s.picking {
		s.filter, cmd = s.filter.Update(msg)
	} else if s.catalog != nil && s.catalog.searching {
		s.catalog.filter, cmd = s.catalog.filter.Update(msg)
	} else if s.catalog == nil {
		tab := s.tabs[s.active]
		if tab.resultFocus {
			tab.result, cmd = tab.result.Update(msg)
		} else {
			tab.editor, cmd = tab.editor.Update(msg)
		}
	}
	return cmd
}

func (s *shellWorkspace) addTab(connection cliConnection, database string) {
	s.clearCompletion()
	editor := textarea.New()
	editor.Prompt = "> "
	editor.ShowLineNumbers = false
	editor.CharLimit = 0
	editor.MaxWidth = 0
	// A whitespace placeholder is trimmed by textarea.placeholderView and
	// leaves no cell for the cursor. Empty uses the normal input renderer.
	editor.Placeholder = ""
	editor.Cursor.SetMode(cursor.CursorBlink)
	result := viewport.New(1, 1)
	result.SetHorizontalStep(8)
	if database == "" {
		database = connection.Database
	}
	s.tabs = append(s.tabs, &shellTab{
		id: id.New(), connection: connection, database: database, editor: editor, result: result,
		summary: "Ready",
	})
	s.active, s.picking = len(s.tabs)-1, false
	s.workspaceDirty = true
}

func (s *shellWorkspace) selectTab(index int) tea.Cmd {
	s.clearHistory()
	s.catalog = nil
	s.clearCompletion()
	s.active, s.picking = index, false
	return tea.Batch(s.focus(), s.checkActiveConnection(false))
}

func (s *shellWorkspace) cycle(direction int) tea.Cmd {
	if len(s.tabs) == 0 {
		return nil
	}
	return s.selectTab((s.active + direction + len(s.tabs)) % len(s.tabs))
}

func (s *shellWorkspace) closeTab() tea.Cmd {
	if len(s.tabs) == 0 || s.picking || s.catalog != nil || s.history != nil {
		return nil
	}
	if s.tabs[s.active].cancel != nil {
		s.notice = "This tab has a running query. Use F8 to cancel it before closing."
		return nil
	}
	copy(s.tabs[s.active:], s.tabs[s.active+1:])
	s.tabs[len(s.tabs)-1] = nil
	s.tabs = s.tabs[:len(s.tabs)-1]
	if len(s.tabs) == 0 {
		return s.openPicker(false)
	}
	return s.selectTab(min(s.active, len(s.tabs)-1))
}

func (s *shellWorkspace) runningCount() int {
	count := 0
	for _, tab := range s.tabs {
		if tab.cancel != nil {
			count++
		}
	}
	return count
}

func (s *shellWorkspace) startQuery(tab *shellTab) tea.Cmd {
	source := strings.TrimSpace(tab.editor.Value())
	if cmd, handled := s.shellLocalCommand(tab, source); handled {
		return cmd
	}
	if tab.connection.Engine == "" {
		s.notice = "This saved connection is unavailable. Use Ctrl+G to open another connection."
		return nil
	}
	if tab.cancel != nil {
		s.notice = "A query is already running in this tab. Open another tab to run a second query."
		return nil
	}
	if source == "" {
		s.notice = "Enter a query first."
		return nil
	}
	switchSource := source
	if (tab.connection.Engine == "redis" || tab.connection.Engine == "valkey") && strings.HasPrefix(strings.ToUpper(source), "SELECT ") {
		switchSource = "use " + strings.TrimSpace(source[len("SELECT "):])
	}
	if database, ok := shellDatabaseCommand(switchSource); ok {
		if tab.connection.Engine == "sqlite" || tab.connection.Engine == "duckdb" {
			s.notice = "Use F4 to open a database file."
			return nil
		}
		tab.database = database
		tab.editor.Reset()
		tab.appendShellText(shellPrompt(tab) + source + "\nSwitched database\n\n")
		s.workspaceDirty = true
		return nil
	}
	ctx, cancel := context.WithCancel(s.ctx)
	tab.cancel, tab.summary, tab.marker = cancel, "Running…", "run"
	tab.appendShellText(shellTranscriptCommand(tab, source))
	tab.editor.Reset()
	s.workspaceDirty = true
	if len(tab.history) == 0 || tab.history[len(tab.history)-1] != source {
		tab.history = append(tab.history, source)
		if len(tab.history) > 100 {
			tab.history = tab.history[1:]
		}
	}
	tab.historyIndex = len(tab.history)
	connection, database := tab.connection, tab.database
	return func() tea.Msg {
		result, err := s.session.query(ctx, connection, database, source, s.maxRows)
		if err != nil && errors.Is(ctx.Err(), context.Canceled) {
			return shellQueryFinished{tab: tab, summary: "Cancelled", marker: "stop"}
		}
		var output strings.Builder
		ran := err == nil || len(result.Columns) > 0 || len(result.More) > 0
		if ran && s.format == "json" {
			if encodeErr := json.NewEncoder(&output).Encode(result); err == nil {
				err = encodeErr
			}
		} else if ran {
			// A script shows every result it produced, each with its own
			// summary line, the way Studio lists one result per statement.
			sets := result.results()
			for index, set := range sets {
				if index > 0 {
					output.WriteString("\n")
				}
				if s.format == "table" && set.displayText != "" {
					text := set.displayText
					if connection.Engine == "mongodb" {
						text = shellHighlightEditorColors(text, text, 0, shellSyntaxColorsFor("mongodb", text))
					}
					output.WriteString(text)
				} else if printErr := printCLIRows(&output, set.Columns, set.Rows, s.format); printErr != nil && err == nil {
					err = printErr
				}
				if len(sets) > 1 {
					output.WriteString(cliResultSummary(connection.Engine, set) + "\n")
				}
			}
		}
		if err != nil {
			content := terminalCell(err.Error())
			if output.Len() > 0 {
				content = strings.TrimSuffix(output.String(), "\n") + "\n" + content
			}
			return shellQueryFinished{tab: tab, content: content, summary: "Query failed", marker: "err"}
		}
		summary := cliResultSummary(connection.Engine, result)
		if more := len(result.More); more > 0 {
			summary = fmt.Sprintf("%d results", more+1)
		}
		if result.PolicyNotice != "" {
			summary += " · " + terminalCell(result.PolicyNotice)
		} else if result.Truncated {
			summary += " · truncated"
		}
		content := output.String()
		if s.format == "csv" {
			content = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\n' && r != '\r' {
					return '�'
				}
				if r == '\r' {
					return -1
				}
				return r
			}, content)
		}
		var key *shellCatalogKey
		if info, err := sqlguard.ParseDialect(sqlguard.DialectForEngine(connection.Engine), source); err == nil && info.Kind == sqlguard.DDL {
			value := shellCatalogKey{connection.ID, database}
			key = &value
		}
		return shellQueryFinished{tab: tab, content: strings.TrimSuffix(content, "\n"), summary: summary, marker: "done", result: &result, schemaKey: key}
	}
}

func (tab *shellTab) recall(previous bool) {
	if len(tab.history) == 0 {
		return
	}
	if previous {
		if tab.historyIndex == len(tab.history) {
			tab.historyDraft = tab.editor.Value()
		}
		tab.historyIndex = max(0, tab.historyIndex-1)
	} else {
		tab.historyIndex = min(len(tab.history), tab.historyIndex+1)
	}
	if tab.historyIndex == len(tab.history) {
		tab.editor.SetValue(tab.historyDraft)
	} else {
		tab.editor.SetValue(tab.history[tab.historyIndex])
	}
}

func (tab *shellTab) completeKeyword() bool {
	prefix := strings.ToUpper(tab.editor.Value())
	if prefix == "" {
		return false
	}
	keywords := shellSQLWords
	var match string
	for _, word := range keywords {
		if strings.HasPrefix(word, prefix) {
			if match != "" {
				return false
			}
			match = word
		}
	}
	if match == "" {
		return false
	}
	tab.editor.SetValue(match + " ")
	return true
}

func (s *shellWorkspace) View() string {
	footer := s.footer()
	var lines []string
	header := shellBrand.Render("rowsetsh")
	if len(s.tabs) > 0 && !s.picking {
		tab := s.tabs[s.active]
		context := shellEngineBadge(tab.connection.Engine) + " " + terminalCell(tab.connection.Name)
		if tab.connection.Environment == "prod" || tab.connection.Environment == "production" {
			context += " · PROD"
		}
		header += "  " + shellConnectionStyle(tab.connection).Render(context)
	}
	if count := s.runningCount(); count > 0 {
		header += fmt.Sprintf(" · %d running", count)
	}
	lines = append(lines, header, s.tabStrip())
	available := max(1, s.height-len(lines)-len(footer))
	if s.help {
		lines = append(lines, s.helpView(available)...)
	} else if s.history != nil {
		lines = append(lines, s.historyView(available)...)
	} else if s.picking {
		lines = append(lines, s.pickerView(available)...)
	} else if s.catalog != nil {
		lines = append(lines, s.catalogView(available)...)
	} else {
		lines = append(lines, s.tabView(available)...)
	}
	for len(lines)+len(footer) < s.height {
		lines = append(lines, "")
	}
	lines = append(lines, footer...)
	if len(lines) > s.height {
		lines = lines[len(lines)-s.height:]
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, s.width, "")
	}
	return strings.Join(lines, "\n")
}

func (s *shellWorkspace) tabStrip() string {
	if len(s.tabs) == 0 {
		return "Connections"
	}
	labels := make([]string, len(s.tabs))
	for i, tab := range s.tabs {
		label := fmt.Sprintf("%d %s", i+1, ansi.Truncate(terminalCell(tab.connection.Name), 22, "…"))
		if tab.connection.Environment == "prod" || tab.connection.Environment == "production" {
			label += " ▲"
		}
		if tab.cancel != nil {
			label += " · ◌ running"
		}
		if i == s.active && !s.picking {
			label = shellConnectionStyle(tab.connection).Bold(true).Render("[" + label + "]")
		}
		labels[i] = label
	}
	start := s.active
	width := ansi.StringWidth(labels[start])
	for start > 0 {
		added := ansi.StringWidth(labels[start-1]) + 2
		if width+added > s.width/2 {
			break
		}
		start--
		width += added
	}
	line := strings.Join(labels[start:], "  ")
	if start > 0 {
		line = "‹ " + line
	}
	return ansi.Truncate(line, s.width, "…")
}

func (s *shellWorkspace) footer() []string {
	var keys []string
	if s.help {
		keys = []string{"Esc/Enter Back", "PgUp/PgDn Scroll", "F1 Help", "Ctrl+Q Quit"}
	} else if s.history != nil {
		switch {
		case s.history.choosing:
			keys = []string{"↑↓ Select", "Enter Choose connection", "Esc Back"}
		case s.history.naming:
			keys = []string{"Enter Save", "Esc Back"}
		case s.history.saved:
			keys = []string{"↑↓ Select", "Enter Load into editor", "Ctrl+G Connections", "Ctrl+L Clear filter", "F7 History", "Esc Editor"}
		default:
			keys = []string{"↑↓ Select", "Enter Load into editor", "Ctrl+S Save", "Ctrl+G Connections", "Ctrl+L Clear search", "Ctrl+U Refresh", "F9 Saved", "Esc Editor"}
		}
	} else if s.picking {
		keys = []string{"F1 Help", "↑↓ Select", "Enter Open", "F7 History", "Ctrl+U Refresh", "Esc Back", "Ctrl+Q Quit"}
	} else if s.catalog != nil {
		keys = []string{"/ Filter", "Ctrl+L Clear filter", "↑↓ Select", "Enter Browse", "Backspace Up", "Ctrl+D Open query tab", "Ctrl+U Refresh", "Esc Editor"}
		if s.catalog.level == 3 {
			keys = append([]string{"Tab Columns/Indexes"}, keys...)
		}
		if s.catalog.searching {
			keys = []string{"↑↓ Select", "Enter Browse", "Ctrl+L Clear filter", "Esc Clear search"}
		}
	} else {
		keys = []string{"Enter Run", "Shift+Enter Line", "Tab Complete", "Ctrl+G Connect", "Ctrl+T Tab", "F6 Switch",
			"F4 Schema", "F7 History", "F9 Saved", "F8 Cancel", "Ctrl+L Clear", "Ctrl+Q Quit"}
		keys = append([]string{"F1 Help"}, keys...)
	}
	notice := s.notice
	if s.quitting {
		notice = "Saving workspace…"
	} else if s.workspaceError != nil && notice == "" {
		notice = "Workspace save failed: " + terminalCell(s.workspaceError.Error())
		if s.quitSaveFailed {
			notice = "Workspace save failed. Ctrl+Q quits without saving. Press another key to keep editing."
		}
	}
	status := s.connectionStatus()
	if notice != "" && status != "" {
		status += " · "
	}
	lines := []string{status + notice}
	var row string
	for _, key := range keys {
		combo, action, _ := strings.Cut(key, " ")
		key = shellKeyCap.Render("["+combo+"]") + " " + action
		if row != "" && ansi.StringWidth(row)+3+ansi.StringWidth(key) > s.width {
			lines = append(lines, shellMuted.Render(row))
			row = ""
		}
		if row != "" {
			row += "   "
		}
		row += key
	}
	return append(lines, shellMuted.Render(row))
}

func (s *shellWorkspace) pickerView(height int) []string {
	title := "Open a saved connection"
	if s.newTab {
		title = "New tab · choose a connection"
	}
	s.filter.Width = max(1, s.width-2)
	lines := []string{title, s.filter.View()}
	choices := s.filteredConnections()
	if len(choices) == 0 {
		if len(s.connections) == 0 {
			return append(lines, "No saved connections. Add one in Studio with rowset open.")
		}
		return append(lines, "No matching connections.")
	}
	count := max(1, height-len(lines))
	start := max(0, s.choice-count+1)
	for i := start; i < min(start+count, len(choices)); i++ {
		connection := choices[i]
		details := connection.Engine
		if connection.Database != "" {
			details += " · " + terminalCell(connection.Database)
		}
		details = shellEngineBadge(connection.Engine) + " " + details
		if connection.Environment == "prod" || connection.Environment == "production" {
			details += " · ▲ PROD"
		}
		label := terminalCell(connection.Name) + "  " + shellMuted.Render(details)
		if s.choice == i {
			label = lipgloss.NewStyle().Reverse(true).Bold(true).Render("▶ "+terminalCell(connection.Name)) + "  " + shellMuted.Render(details)
		} else {
			label = "  " + label
		}
		lines = append(lines, label)
	}
	return lines
}

func shellPrompt(tab *shellTab) string { return shellPromptWidth(tab, 0) }

func shellPromptWidth(tab *shellTab, width int) string {
	name := terminalCell(tab.connection.Name)
	engine := terminalCell(tab.connection.Engine)
	database := terminalCell(shellDatabaseLabel(tab.connection.Engine, tab.database))
	identity := database
	if tab.connection.Username != "" {
		identity = terminalCell(tab.connection.Username)
		if database != "" {
			identity += "@" + database
		}
	}
	context := engine
	if identity != "" {
		if context != "" {
			context += " · "
		}
		context += identity
	}
	suffix := "[" + context + "]> "
	if width > 0 && name != "" {
		available := width - ansi.StringWidth(suffix) - 1
		if available > 0 {
			name = ansi.Truncate(name, available, "…")
		}
	}
	if name != "" {
		suffix = name + " " + suffix
	}
	if width > 0 {
		suffix = ansi.Truncate(suffix, width, "…> ")
	}
	return suffix
}

// Keep unfinished strings and brackets in the input, as database shells do.
func shellInputComplete(engine, source string) bool {
	if strings.TrimSpace(source) == "" {
		return false
	}
	switch engine {
	case "mongodb":
		return shellMongoComplete(source)
	case "elasticsearch":
		return json.Valid([]byte(source))
	case "redis", "valkey":
		return shellMongoComplete(source)
	}
	_, err := sqlguard.LexDialect(sqlguard.DialectForEngine(engine), source)
	if err != nil {
		return !strings.Contains(err.Error(), "unterminated") && !strings.Contains(err.Error(), "unbalanced parenthesis")
	}
	return true
}

func shellConnectionStyle(connection cliConnection) lipgloss.Style {
	if connection.Environment == "prod" || connection.Environment == "production" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	}
	if connection.Environment == "test" || connection.Environment == "staging" {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("220"))
	}
	colors := map[string]string{"postgres": "75", "mongodb": "77", "mysql": "81", "mariadb": "81", "sqlite": "147", "duckdb": "221", "redis": "203", "valkey": "203"}
	color := colors[connection.Engine]
	if color == "" {
		color = "81"
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
}

func (s *shellWorkspace) tabView(height int) []string {
	tab := s.tabs[s.active]
	menu := s.completionView(height)
	prompt := shellPromptWidth(tab, max(2, s.width-16))
	if tab.connection.Environment == "prod" || tab.connection.Environment == "production" {
		prompt = "[PROD] " + prompt
	}
	// Leave space for typing even on a narrow terminal.
	prompt = ansi.Truncate(prompt, max(2, s.width-16), "…> ")
	promptWidth := ansi.StringWidth(prompt)
	tab.editor.SetPromptFunc(promptWidth, func(line int) string {
		if line == 0 {
			return shellConnectionStyle(tab.connection).Bold(true).Render(prompt)
		}
		return shellMuted.Render(strings.Repeat(" ", max(0, promptWidth-3)) + "-> ")
	})
	tab.editor.SetWidth(s.width)
	editorHeight := 0
	for _, line := range strings.Split(tab.editor.Value(), "\n") {
		editorHeight += max(1, (ansi.StringWidth(line)+max(1, s.width-promptWidth)-1)/max(1, s.width-promptWidth))
	}
	editorHeight = min(6, max(1, editorHeight))
	tab.editor.SetHeight(editorHeight)
	outputSpace := max(1, height-editorHeight-len(menu))
	tab.result.Width = s.width
	// SetContent already split the transcript. Redrawing the cursor or typing
	// must not rescan megabytes of output just to count its lines.
	tab.result.Height = min(outputSpace, max(1, tab.result.TotalLineCount()))
	var lines []string
	if tab.transcript != "" {
		if !tab.resultFocus {
			tab.result.GotoBottom()
		}
		lines = strings.Split(tab.result.View(), "\n")
		for i, line := range lines {
			width := ansi.StringWidth(strings.TrimRight(ansi.Strip(line), " "))
			lines[i] = ansi.Cut(line, 0, width)
		}
	}
	if tab.connection.Engine == "" {
		lines = append(lines, "Connection unavailable · "+terminalCell(tab.connection.Name))
	}
	if tab.cancel != nil {
		lines = append(lines, shellMuted.Render("Running · F8 cancels · F6 switches tabs"))
	}
	editorView := tab.editor.View()
	switch tab.connection.Engine {
	case "redis", "valkey", "elasticsearch", "":
	default:
		source := tab.editor.Value()
		if tab.syntaxSource != source || tab.syntaxEngine != tab.connection.Engine {
			tab.syntaxSource = source
			tab.syntaxEngine = tab.connection.Engine
			tab.syntaxColors = shellSyntaxColorsFor(tab.connection.Engine, source)
		}
		editorView = shellHighlightEditorColors(editorView, source, promptWidth, tab.syntaxColors)
	}
	lines = append(lines, strings.Split(editorView, "\n")...)
	lines = append(lines, menu...)
	return lines
}

func (s *shellWorkspace) completionView(height int) []string {
	menu := s.completion
	if menu == nil || height < 5 {
		return nil
	}
	lines := []string{shellMuted.Render("Suggestions · ↑↓ select · Tab insert · Enter run · Esc close")}
	count := min(5, max(1, (height-4)/2))
	start := max(0, menu.index-count+1)
	for i := start; i < min(start+count, len(menu.items)); i++ {
		item := menu.items[i]
		label := terminalCell(item.label)
		if item.detail != "" {
			label += "  " + shellMuted.Render(terminalCell(item.detail))
		}
		if i == menu.index {
			lines = append(lines, shellAccent.Render("> ")+label)
		} else {
			lines = append(lines, "  "+label)
		}
	}
	return lines
}

func shellTranscriptCommand(tab *shellTab, source string) string {
	lines := strings.Split(source, "\n")
	lines[0] = shellPrompt(tab) + lines[0]
	for i := 1; i < len(lines); i++ {
		lines[i] = "  -> " + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}
