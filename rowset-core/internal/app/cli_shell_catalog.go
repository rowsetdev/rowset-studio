package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"golang.org/x/text/unicode/norm"
)

type shellSchema struct {
	Name   string
	Tables []shellTable
	Views  []shellTable
}

type shellTable struct {
	Name    string
	Columns []shellColumn
	Indexes []engine.Index
}

type shellColumn struct {
	Name       string
	DataType   string
	Nullable   bool
	PK         bool `json:"pk"`
	References string
	Default    string
	Generated  string
	Comment    string
}

type shellCatalogKey struct {
	connection string
	database   string
}

type shellSchemaEntry struct {
	version uint64
	schemas []shellSchema
	warning string
	err     error
	loaded  time.Time
	loading bool
}

type shellSchemaLoaded struct {
	key   shellCatalogKey
	entry shellSchemaEntry
}

type shellDatabasesLoaded struct {
	browser   *shellCatalogBrowser
	databases []string
	err       error
}

type shellCatalogBrowser struct {
	filter         textinput.Model
	searching      bool
	parents        [3]string
	indexes        bool
	indexesLoaded  bool
	indexesLoading bool
	indexesVersion int
	indexesError   error
	mongoIndexes   []shellCatalogItem
	tab            *shellTab
	databases      []string
	database       string
	schema         *shellSchema
	table          *shellTable
	level          int
	choice         int
	loading        bool
	err            error
}

type shellCatalogIndexesLoaded struct {
	browser   *shellCatalogBrowser
	database  string
	tableName string
	version   int
	items     []shellCatalogItem
	err       error
}

func (s *shellWorkspace) loadCatalogIndexes() tea.Cmd {
	catalog := s.catalog
	if catalog.indexesLoading {
		return nil
	}
	catalog.indexesLoading = true
	catalog.indexesVersion++
	tableName, version := catalog.table.Name, catalog.indexesVersion
	connectionID, database := catalog.tab.connection.ID, catalog.database
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		result, err := s.session.mongoShellIndexes(ctx, connectionID, database, tableName)
		var items []shellCatalogItem
		for _, row := range result.Rows {
			items = append(items, shellCatalogItem{name: fmt.Sprint(row[0]), detail: cliCellText(row[1]) + " · " + cliCellText(row[2])})
		}
		return shellCatalogIndexesLoaded{browser: catalog, database: database, tableName: tableName, version: version, items: items, err: err}
	}
}

type shellCatalogItem struct {
	name   string
	detail string
	schema *shellSchema
	table  *shellTable
}

func (s *shellWorkspace) refreshCatalogObject(key shellCatalogKey, entry shellSchemaEntry) {
	catalog := s.catalog
	if catalog == nil || catalog.level != 3 || catalog.table == nil || entry.err != nil || key != (shellCatalogKey{catalog.tab.connection.ID, catalog.database}) {
		return
	}
	for i := range entry.schemas {
		schema := &entry.schemas[i]
		if schema.Name != catalog.schema.Name {
			continue
		}
		for _, tables := range [][]shellTable{schema.Tables, schema.Views} {
			for j := range tables {
				if tables[j].Name == catalog.table.Name {
					catalog.schema, catalog.table = schema, &tables[j]
					return
				}
			}
		}
	}
	catalog.level, catalog.choice = 1, 0
	catalog.table, catalog.schema = nil, nil
	catalog.filter.Reset()
	catalog.searching = false
	s.notice = "The object is no longer in the refreshed schema."
}

func (s *shellWorkspace) loadSchema(key shellCatalogKey, refresh bool) tea.Cmd {
	entry := s.schemas[key]
	if !refresh && (entry.loading || time.Since(entry.loaded) < time.Minute) {
		return nil
	}
	entry.loading = true
	entry.version++
	s.schemas[key] = entry
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
		defer cancel()
		params := url.Values{"database": {key.database}}
		if refresh {
			params.Set("refresh", "1")
		}
		var response struct {
			Schemas  []shellSchema
			Warnings []string
		}
		path := "/connections/" + url.PathEscape(key.connection) + "/schema?" + params.Encode()
		err := s.session.sessionRequest(ctx, http.MethodGet, path, nil, &response)
		return shellSchemaLoaded{key, shellSchemaEntry{
			version: entry.version, schemas: response.Schemas, warning: strings.Join(response.Warnings, " · "),
			loaded: time.Now(), err: err,
		}}
	}
}

func (s *shellWorkspace) openCatalog(tab *shellTab) tea.Cmd {
	s.clearCompletion()
	filter := textinput.New()
	filter.Prompt = "Filter> "
	filter.Placeholder = " "
	filter.CharLimit = 200
	filter.Cursor.SetMode(cursor.CursorStatic)
	s.catalog = &shellCatalogBrowser{tab: tab, filter: filter}
	return tea.Batch(s.focus(), s.loadCatalogDatabases())
}

func (s *shellWorkspace) loadCatalogDatabases() tea.Cmd {
	catalog := s.catalog
	if catalog.loading {
		return nil
	}
	catalog.loading = true
	connection, database := catalog.tab.connection, catalog.tab.database
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
		defer cancel()
		var response struct{ Databases []string }
		path := "/connections/" + url.PathEscape(connection.ID) + "/databases"
		err := s.session.sessionRequest(ctx, http.MethodGet, path, nil, &response)
		if database != "" && !slices.Contains(response.Databases, database) {
			response.Databases = append(response.Databases, database)
		}
		sort.Strings(response.Databases)
		return shellDatabasesLoaded{catalog, response.Databases, err}
	}
}

func (s *shellWorkspace) catalogItems() []shellCatalogItem {
	catalog := s.catalog
	var items []shellCatalogItem
	switch catalog.level {
	case 0:
		for _, database := range catalog.databases {
			item := shellCatalogItem{name: database}
			if database == catalog.tab.database {
				item.detail = "current database"
			}
			items = append(items, item)
		}
	case 1:
		entry := s.schemas[shellCatalogKey{catalog.tab.connection.ID, catalog.database}]
		for i := range entry.schemas {
			schema := &entry.schemas[i]
			items = append(items, shellCatalogItem{name: schema.Name, schema: schema})
		}
	case 2:
		for i := range catalog.schema.Tables {
			table := &catalog.schema.Tables[i]
			items = append(items, shellCatalogItem{name: table.Name, detail: "table", table: table})
		}
		for i := range catalog.schema.Views {
			view := &catalog.schema.Views[i]
			items = append(items, shellCatalogItem{name: view.Name, detail: "view", table: view})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].name < items[j].name })
	case 3:
		if catalog.indexes {
			if catalog.tab.connection.Engine == "mongodb" {
				items = catalog.mongoIndexes
				break
			}
			for _, index := range catalog.table.Indexes {
				items = append(items, shellCatalogItem{name: index.Name, detail: shellIndexDescription(index)})
			}
			break
		}
		for _, column := range catalog.table.Columns {
			detail := column.DataType
			if column.PK {
				detail += " · PK"
			}
			if !column.Nullable {
				detail += " · NOT NULL"
			}
			if column.References != "" {
				detail += " · → " + column.References
			}
			items = append(items, shellCatalogItem{name: column.Name, detail: detail})
		}
	}
	search := foldShellSearch(catalog.filter.Value())
	if search == "" {
		return items
	}
	var filtered []shellCatalogItem
	for _, item := range items {
		if strings.Contains(foldShellSearch(item.name+" "+item.detail), search) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func foldShellSearch(value string) string {
	var result strings.Builder
	for _, r := range norm.NFKD.String(value) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if r == 'ı' {
			r = 'i'
		}
		result.WriteRune(r)
	}
	return result.String()
}

func (s *shellWorkspace) handleCatalogInput(msg tea.KeyMsg) tea.Cmd {
	catalog := s.catalog
	key := msg.String()
	if key == "ctrl+l" {
		catalog.filter.Reset()
		catalog.choice = 0
		return nil
	}
	if catalog.searching {
		switch key {
		case "esc":
			catalog.filter.Reset()
			catalog.choice = 0
			catalog.searching = false
			catalog.filter.Blur()
			return nil
		case "enter", "tab", "shift+tab":
			catalog.searching = false
			catalog.filter.Blur()
			return s.handleCatalogKey(key)
		case "up", "down", "pgup", "pgdown", "ctrl+u", "f4":
			return s.handleCatalogKey(key)
		default:
			before := catalog.filter.Value()
			var cmd tea.Cmd
			catalog.filter, cmd = catalog.filter.Update(msg)
			if catalog.filter.Value() != before {
				catalog.choice = 0
			}
			return cmd
		}
	}
	if key == "/" || key == "ctrl+f" {
		catalog.searching = true
		return catalog.filter.Focus()
	}
	return s.handleCatalogKey(key)
}

func (s *shellWorkspace) handleCatalogKey(key string) tea.Cmd {
	catalog := s.catalog
	items := s.catalogItems()
	selection := min(catalog.choice, len(items)-1)
	switch key {
	case "tab", "shift+tab":
		if catalog.level == 3 {
			catalog.filter.Reset()
			catalog.indexes = !catalog.indexes
			catalog.choice = 0
			if catalog.indexes && catalog.tab.connection.Engine == "mongodb" && !catalog.indexesLoaded {
				return s.loadCatalogIndexes()
			}
		}
	case "f4", "esc":
		s.catalog = nil
		return s.focus()
	case "backspace", "left":
		catalog.level = max(0, catalog.level-1)
		catalog.filter.Reset()
		catalog.choice = max(0, slices.IndexFunc(s.catalogItems(), func(item shellCatalogItem) bool { return item.name == catalog.parents[catalog.level] }))
	case "up":
		catalog.choice = max(0, selection-1)
	case "down":
		catalog.choice = max(0, min(len(items)-1, selection+1))
	case "pgup", "pgdown":
		step := max(1, s.height-8)
		if key == "pgup" {
			step = -step
		}
		catalog.choice = max(0, min(len(items)-1, selection+step))
	case "ctrl+u":
		if catalog.level == 3 && catalog.indexes && catalog.tab.connection.Engine == "mongodb" {
			return s.loadCatalogIndexes()
		}
		if catalog.level == 0 {
			return s.loadCatalogDatabases()
		}
		if catalog.level == 3 {
			return s.loadSchema(shellCatalogKey{catalog.tab.connection.ID, catalog.database}, true)
		}
		catalog.level, catalog.choice = 1, 0
		return s.loadSchema(shellCatalogKey{catalog.tab.connection.ID, catalog.database}, true)
	case "ctrl+d":
		database := catalog.database
		var table *shellTable
		if catalog.level == 0 {
			if selection < 0 {
				return nil
			}
			database = items[selection].name
		}
		if catalog.level == 2 && selection >= 0 {
			table = items[selection].table
		}
		if catalog.level == 3 {
			table = catalog.table
		}
		draft := ""
		if table != nil && catalog.schema != nil {
			draft = shellTableQuery(catalog.tab.connection.Engine, catalog.schema.Name, table.Name, s.maxRows)
		}
		s.catalog = nil
		s.addTab(catalog.tab.connection, database)
		if draft != "" {
			s.tabs[s.active].editor.SetValue(draft)
			s.notice = "Table query opened as a draft · Enter runs it"
		}
		return tea.Batch(s.focus(), s.checkActiveConnection(false))
	case "enter", "right":
		if selection < 0 || catalog.level == 3 {
			return nil
		}
		item := items[selection]
		catalog.parents[catalog.level] = item.name
		catalog.level++
		catalog.choice = 0
		catalog.filter.Reset()
		switch catalog.level {
		case 1:
			catalog.database = item.name
			return s.loadSchema(shellCatalogKey{catalog.tab.connection.ID, catalog.database}, false)
		case 2:
			catalog.schema = item.schema
		case 3:
			catalog.table = item.table
			catalog.indexes = false
			catalog.indexesLoaded, catalog.indexesLoading = false, false
			catalog.mongoIndexes, catalog.indexesError = nil, nil
		}
	}
	return nil
}

func (s *shellWorkspace) catalogView(height int) []string {
	catalog := s.catalog
	path := []string{catalog.tab.connection.Name, "Databases"}
	if catalog.level > 0 {
		path = append(path, shellDatabaseLabel(catalog.tab.connection.Engine, catalog.database), "Schemas")
	}
	if catalog.level > 1 {
		path = append(path, catalog.schema.Name, "Objects")
	}
	if catalog.level > 2 {
		section := "Columns"
		if catalog.indexes {
			section = "Indexes"
		}
		path = append(path, catalog.table.Name, section)
	}
	for i, part := range path {
		path[i] = terminalCell(part)
	}
	lines := []string{shellAccent.Render(strings.Join(path, " › "))}
	if catalog.searching {
		catalog.filter.Width = max(1, s.width-10)
		lines = append(lines, catalog.filter.View())
	} else if catalog.filter.Value() != "" {
		lines = append(lines, shellMuted.Render("Filter: "+terminalCell(catalog.filter.Value())+" · / edit · Ctrl+L clear"))
	}
	var warning string
	if catalog.level == 0 {
		if catalog.loading {
			warning = "Loading databases…"
		} else if catalog.err != nil {
			warning = terminalCell(catalog.err.Error())
		}
	} else {
		entry := s.schemas[shellCatalogKey{catalog.tab.connection.ID, catalog.database}]
		switch {
		case entry.loading:
			warning = "Loading schema…"
		case entry.err != nil:
			warning = terminalCell(entry.err.Error())
		default:
			warning = terminalCell(entry.warning)
		}
	}
	if warning != "" {
		lines = append(lines, shellMuted.Render(warning))
	}
	if catalog.level == 3 && catalog.indexes && catalog.tab.connection.Engine == "mongodb" {
		if catalog.indexesLoading {
			lines = append(lines, "Loading indexes…")
		}
		if catalog.indexesError != nil {
			lines = append(lines, terminalCell(catalog.indexesError.Error()))
		}
	}
	items := s.catalogItems()
	if len(items) == 0 {
		if warning == "" {
			if catalog.filter.Value() != "" && !catalog.indexesLoading && catalog.indexesError == nil {
				lines = append(lines, "No matches. Ctrl+L clears the filter.")
			} else if catalog.level == 3 && catalog.indexes {
				if !catalog.indexesLoading && catalog.indexesError == nil {
					lines = append(lines, "No indexes reported.")
				}
			} else {
				lines = append(lines, "No objects found.")
			}
		}
		return lines
	}
	count := max(1, height-len(lines))
	selection := min(catalog.choice, len(items)-1)
	start := max(0, selection-count+1)
	for i := start; i < min(start+count, len(items)); i++ {
		name := items[i].name
		if catalog.level == 0 {
			name = shellDatabaseLabel(catalog.tab.connection.Engine, name)
		}
		line := terminalCell(name)
		if items[i].detail != "" {
			line += "  " + shellMuted.Render(terminalCell(items[i].detail))
		}
		if i == selection {
			lines = append(lines, shellAccent.Render("> ")+line)
		} else {
			lines = append(lines, "  "+line)
		}
	}
	return lines
}

func shellDatabaseLabel(engine, database string) string {
	if database != "" && (engine == "sqlite" || engine == "duckdb") {
		return filepath.Base(database)
	}
	return database
}
