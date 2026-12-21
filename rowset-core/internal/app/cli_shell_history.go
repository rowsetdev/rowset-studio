package app

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
)

type shellHistoryView struct {
	connection cliConnection
	filter     textinput.Model
	saved      bool
	choosing   bool
	search     string
	choice     int
	items      []shellQueryEntry
	version    int
	cancel     context.CancelFunc
	loading    bool
	err        error
	naming     bool
	namingSQL  string
	saving     bool
}

type shellQueryEntry struct {
	name   string
	sql    string
	detail string
}

type shellHistoryLoaded struct {
	view    *shellHistoryView
	version int
	items   []shellQueryEntry
	err     error
}

type shellQuerySaved struct {
	view *shellHistoryView
	name string
	err  error
}

type shellHistoryRecalled struct {
	tab   *shellTab
	draft string
	items []domain.QueryHistory
	err   error
}

func (s *cliSession) queryHistory(ctx context.Context, connectionID, search string) ([]domain.QueryHistory, error) {
	path := "/connections/" + url.PathEscape(connectionID) + "/history"
	if search != "" {
		path += "?" + url.Values{"q": {search}}.Encode()
	}
	var result struct{ History []domain.QueryHistory }
	err := s.sessionRequest(ctx, http.MethodGet, path, nil, &result)
	return result.History, err
}

func (s *cliSession) savedQueries(ctx context.Context, connectionID string) ([]shellQueryEntry, error) {
	var result struct{ Queries []domain.SavedQuery }
	if err := s.sessionRequest(ctx, http.MethodGet, "/saved-queries", nil, &result); err != nil {
		return nil, err
	}
	var items []shellQueryEntry
	for _, query := range result.Queries {
		if query.ConnectionID == connectionID {
			items = append(items, shellQueryEntry{name: query.Name, sql: query.SQL, detail: query.CreatedAt})
		}
	}
	return items, nil
}

func (s *cliSession) saveQuery(ctx context.Context, connectionID, name, sql string) error {
	input := map[string]string{"connectionId": connectionID, "name": name, "sql": sql}
	return s.sessionRequest(ctx, http.MethodPost, "/saved-queries", input, nil)
}

func (v *shellHistoryView) searchPlaceholder() string {
	if v.saved {
		return "Filter saved queries"
	}
	return "Search query history"
}

// visibleItems applies the filter locally to saved queries; history is
// already searched by the server.
func (v *shellHistoryView) visibleItems() []shellQueryEntry {
	search := strings.ToLower(strings.TrimSpace(v.filter.Value()))
	if !v.saved || search == "" {
		return v.items
	}
	var items []shellQueryEntry
	for _, item := range v.items {
		if strings.Contains(strings.ToLower(item.name), search) || strings.Contains(strings.ToLower(item.sql), search) {
			items = append(items, item)
		}
	}
	return items
}

// nameSavedQuery turns the filter into a name prompt for sql.
func (s *shellWorkspace) nameSavedQuery(connection cliConnection, sql string) tea.Cmd {
	view := s.history
	view.connection = connection
	view.search = view.filter.Value()
	view.naming, view.namingSQL = true, sql
	view.filter.Reset()
	view.filter.Placeholder = "Name this query"
	return s.focus()
}

func (s *shellWorkspace) handleNamingKey(msg tea.KeyMsg) tea.Cmd {
	view := s.history
	if view.saving {
		return nil
	}
	switch msg.String() {
	case "esc":
		view.naming, view.namingSQL = false, ""
		view.filter.SetValue(view.search)
		view.filter.Placeholder = view.searchPlaceholder()
		return s.focus()
	case "enter":
		name := strings.TrimSpace(view.filter.Value())
		if name == "" {
			s.notice = "Type a name for the query."
			return nil
		}
		connectionID, sql := view.connection.ID, view.namingSQL
		view.saving = true
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
			defer cancel()
			return shellQuerySaved{view, name, s.session.saveQuery(ctx, connectionID, name, sql)}
		}
	}
	var cmd tea.Cmd
	view.filter, cmd = view.filter.Update(msg)
	return cmd
}

func (s *shellWorkspace) finishQuerySaved(msg shellQuerySaved) {
	msg.view.saving = false
	if msg.err != nil {
		s.notice = "Could not save query: " + terminalCell(msg.err.Error())
		return
	}
	s.notice = "Saved " + terminalCell(msg.name)
	if view := s.history; view == msg.view {
		view.naming, view.namingSQL = false, ""
		view.filter.SetValue(view.search)
		view.filter.Placeholder = view.searchPlaceholder()
	}
}

func (s *shellWorkspace) openSavedQueries() tea.Cmd {
	return s.openQueryList(true)
}

func (s *shellWorkspace) openHistory() tea.Cmd {
	return s.openQueryList(false)
}

func (s *shellWorkspace) openQueryList(saved bool) tea.Cmd {
	var connection cliConnection
	if s.history != nil {
		mode := s.history.saved
		connection = s.history.connection
		s.clearHistory()
		if mode == saved {
			return s.focus()
		}
	}
	if len(s.tabs) == 0 && len(s.connections) == 0 {
		s.notice = "Add a saved connection to open your queries."
		return nil
	}
	s.catalog = nil
	s.clearCompletion()
	filter := textinput.New()
	s.history = &shellHistoryView{filter: filter, saved: saved}
	s.history.filter.Placeholder = s.history.searchPlaceholder()
	if connection.ID == "" && len(s.tabs) > 0 {
		connection = s.tabs[s.active].connection
	}
	if connection.Engine != "" {
		s.history.connection = connection
		s.picking = false
		return tea.Batch(s.focus(), s.loadHistory(false))
	}
	s.history.choosing = true
	s.history.filter.Placeholder = "Find a saved connection"
	return s.focus()
}

func (s *shellWorkspace) clearHistory() {
	if s.history != nil && s.history.cancel != nil {
		s.history.cancel()
	}
	s.history = nil
}

func (s *shellWorkspace) loadHistory(debounce bool) tea.Cmd {
	view := s.history
	if view.cancel != nil {
		view.cancel()
	}
	ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
	view.version++
	view.cancel, view.loading, view.err, view.choice, view.items = cancel, true, nil, 0, nil
	version, connectionID, search := view.version, view.connection.ID, view.filter.Value()
	saved := view.saved
	return func() tea.Msg {
		defer cancel()
		if debounce {
			timer := time.NewTimer(180 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return nil
			}
		}
		if saved {
			items, err := s.session.savedQueries(ctx, connectionID)
			return shellHistoryLoaded{view, version, items, err}
		}
		history, err := s.session.queryHistory(ctx, connectionID, strings.TrimSpace(search))
		items := make([]shellQueryEntry, 0, len(history))
		for _, entry := range history {
			items = append(items, shellQueryEntry{sql: entry.SQL, detail: entry.CreatedAt + " · " + entry.Status})
		}
		return shellHistoryLoaded{view, version, items, err}
	}
}

func (s *shellWorkspace) updateHistoryInput(msg tea.Msg) tea.Cmd {
	view := s.history
	before := view.filter.Value()
	var cmd tea.Cmd
	view.filter, cmd = view.filter.Update(msg)
	if before == view.filter.Value() {
		return cmd
	}
	view.choice = 0
	if view.choosing || view.saved {
		return cmd
	}
	return tea.Batch(cmd, s.loadHistory(true))
}

func (s *shellWorkspace) handleHistoryKey(msg tea.KeyMsg) tea.Cmd {
	view := s.history
	if view.naming {
		return s.handleNamingKey(msg)
	}
	var connections []cliConnection
	items := view.visibleItems()
	count := len(items)
	if view.choosing {
		connections = filterShellConnections(s.connections, view.filter.Value())
		count = len(connections)
	}
	switch msg.String() {
	case "esc":
		if view.choosing && view.connection.ID != "" {
			view.choosing = false
			view.filter.Placeholder = view.searchPlaceholder()
			view.filter.SetValue(view.search)
			view.choice = 0
			return s.focus()
		}
		s.clearHistory()
		return s.focus()
	case "ctrl+g":
		if !view.choosing {
			view.search = view.filter.Value()
			view.choosing, view.choice = true, 0
			view.filter.Reset()
			view.filter.Placeholder = "Find a saved connection"
		}
	case "up":
		view.choice = max(0, view.choice-1)
	case "down":
		view.choice = min(max(0, count-1), view.choice+1)
	case "pgup", "pgdown":
		step := max(1, s.height-10)
		if msg.String() == "pgup" {
			step = -step
		}
		view.choice = max(0, min(count-1, view.choice+step))
	case "ctrl+u":
		if !view.choosing && !view.saved {
			return s.loadHistory(false)
		}
	case "ctrl+s":
		if !view.choosing && !view.saved && view.choice < count {
			return s.nameSavedQuery(view.connection, items[view.choice].sql)
		}
	case "ctrl+l":
		view.filter.Reset()
		view.choice = 0
		if !view.choosing {
			return s.loadHistory(false)
		}
	case "enter":
		if view.choice >= count {
			return nil
		}
		if view.choosing {
			view.connection = connections[view.choice]
			view.choosing = false
			view.filter.SetValue(view.search)
			view.filter.Placeholder = view.searchPlaceholder()
			return s.loadHistory(false)
		}
		item := items[view.choice]
		cmd := s.loadHistoryDraft(view.connection, item.sql)
		if item.name != "" {
			s.notice = "Opened " + terminalCell(item.name)
		}
		return cmd
	default:
		return s.updateHistoryInput(msg)
	}
	return nil
}

func (s *shellWorkspace) loadHistoryDraft(connection cliConnection, sql string) tea.Cmd {
	s.clearHistory()
	database := connection.Database
	if len(s.tabs) > 0 {
		tab := s.tabs[s.active]
		if tab.connection.ID == connection.ID {
			database = tab.database
			if tab.editor.Value() == "" || tab.editor.Value() == sql {
				tab.editor.SetValue(sql)
				tab.resultFocus = false
				s.workspaceDirty = true
				return s.focus()
			}
		}
	}
	s.addTab(connection, database)
	s.tabs[s.active].editor.SetValue(sql)
	return s.focus()
}

func (s *shellWorkspace) recallHistory(tab *shellTab, previous bool) tea.Cmd {
	if !previous || tab.historyLoaded || tab.connection.Engine == "" {
		tab.recall(previous)
		return nil
	}
	if tab.historyLoading {
		return nil
	}
	tab.historyLoading = true
	s.notice = "Loading connection history…"
	draft, connectionID := tab.editor.Value(), tab.connection.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
		defer cancel()
		items, err := s.session.queryHistory(ctx, connectionID, "")
		return shellHistoryRecalled{tab, draft, items, err}
	}
}

func (s *shellWorkspace) finishHistoryRecall(msg shellHistoryRecalled) {
	tab := msg.tab
	tab.historyLoading = false
	active := len(s.tabs) > 0 && s.tabs[s.active] == tab &&
		!s.picking && s.catalog == nil && s.history == nil && !tab.resultFocus
	if msg.err == nil {
		tab.historyLoaded = true
		// Local entries can be newer than the activity log. Merge in
		// reverse order so each distinct query keeps its latest position.
		seen := make(map[string]bool)
		var newest []string
		add := func(sql string) {
			if sql != "" && !seen[sql] {
				seen[sql] = true
				newest = append(newest, sql)
			}
		}
		for i := len(tab.history) - 1; i >= 0; i-- {
			add(tab.history[i])
		}
		for _, item := range msg.items {
			add(item.SQL)
		}
		slices.Reverse(newest)
		tab.history, tab.historyIndex = newest, len(newest)
	}
	if !active || tab.editor.Value() != msg.draft {
		return
	}
	if msg.err != nil && len(tab.history) == 0 {
		s.notice = "Could not load history: " + terminalCell(msg.err.Error())
		return
	}
	s.notice = ""
	tab.recall(true)
	s.workspaceDirty = true
}

func (s *shellWorkspace) historyView(height int) []string {
	view := s.history
	view.filter.Width = max(1, s.width-2)
	section := "Query history"
	if view.saved {
		section = "Saved queries"
	}
	title := section + " · " + terminalCell(view.connection.Name)
	if view.choosing {
		title = section + " · choose a connection"
	} else if view.naming {
		title = "Save query · " + terminalCell(view.connection.Name)
		lines := []string{shellAccent.Render(title), view.filter.View()}
		for _, line := range strings.Split(strings.ReplaceAll(view.namingSQL, "\r\n", "\n"), "\n") {
			if len(lines) >= height {
				break
			}
			lines = append(lines, terminalCell(line))
		}
		return lines
	}
	lines := []string{shellAccent.Render(title), view.filter.View()}
	if view.choosing {
		connections := filterShellConnections(s.connections, view.filter.Value())
		if len(connections) == 0 {
			return append(lines, "No matching connections.")
		}
		count := max(1, height-len(lines))
		start := max(0, view.choice-count+1)
		for i := start; i < min(start+count, len(connections)); i++ {
			connection := connections[i]
			label := terminalCell(connection.Name) + "  " + shellMuted.Render(terminalCell(connection.Engine))
			lines = append(lines, shellHistoryRow(label, i == view.choice))
		}
		return lines
	}
	items := view.visibleItems()
	switch {
	case view.loading:
		return append(lines, "Loading queries…")
	case view.err != nil:
		return append(lines, "Could not load queries: "+terminalCell(view.err.Error()))
	case len(items) == 0:
		return append(lines, "No matching queries.")
	}

	item := items[view.choice]
	preview := strings.Split(strings.ReplaceAll(item.sql, "\r\n", "\n"), "\n")
	previewHeight := min(len(preview), min(5, max(0, (height-4)/2)))
	count := max(1, height-len(lines)-previewHeight-1)
	start := max(0, view.choice-count+1)
	for i := start; i < min(start+count, len(items)); i++ {
		entry := items[i]
		label := entry.name
		if label == "" {
			label = strings.Join(strings.Fields(entry.sql), " ")
		}
		label = shellMuted.Render(terminalCell(entry.detail)) + "  " + terminalCell(label)
		lines = append(lines, shellHistoryRow(label, i == view.choice))
	}
	if previewHeight > 0 {
		label := "Selected query"
		if len(preview) > previewHeight {
			label += " · first lines"
		}
		lines = append(lines, shellMuted.Render(label))
		for _, line := range preview[:previewHeight] {
			lines = append(lines, terminalCell(line))
		}
	}
	return lines
}

func shellHistoryRow(label string, selected bool) string {
	if selected {
		return shellAccent.Render("> ") + label
	}
	return "  " + label
}
