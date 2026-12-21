package app

import (
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

type shellEdit struct {
	source     string
	line       int
	start, end int
	offset     int
	prefix     string
}

type shellSuggestion struct {
	label, insert, detail string
}

type shellCompletion struct {
	edit  shellEdit
	items []shellSuggestion
	index int
}

type shellCompletionDue struct {
	tab  *shellTab
	edit shellEdit
}

func shellScheduleCompletion(tab *shellTab) tea.Cmd {
	edit := shellCursorEdit(tab.editor)
	if edit.prefix == "" && !strings.HasSuffix(strings.TrimRight(edit.source[:edit.offset], " "), ".") {
		tokens, _ := sqlguard.LexForCompletion(sqlguard.DialectForEngine(tab.connection.Engine), edit.source[:edit.offset])
		if len(tokens) == 0 || !shellTableKeyword(tokens[len(tokens)-1]) {
			return nil
		}
	}
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return shellCompletionDue{tab, edit} })
}

type shellCompletionRequest struct {
	tab    *shellTab
	edit   shellEdit
	insert bool
}

func (s *shellWorkspace) clearCompletion() {
	s.completion, s.completionRequest = nil, nil
}

func (s *shellWorkspace) requestCompletion(tab *shellTab, insert bool) tea.Cmd {
	switch tab.connection.Engine {
	case "", "redis", "valkey", "elasticsearch":
		return nil
	}
	edit := shellCursorEdit(tab.editor)
	key := shellCatalogKey{tab.connection.ID, tab.database}
	entry := s.schemas[key]
	if !insert {
		s.showCompletions(tab, edit, false)
	}
	cmd := s.loadSchema(key, false)
	if len(entry.schemas) > 0 || !entry.loaded.IsZero() && !entry.loading && cmd == nil {
		s.showCompletions(tab, edit, insert)
	} else {
		s.completionRequest = &shellCompletionRequest{tab, edit, insert}
		if insert {
			s.notice = "Loading table and column names…"
		}
	}
	return cmd
}

func (s *shellWorkspace) finishCompletion(key shellCatalogKey) {
	request := s.completionRequest
	if request == nil || key != (shellCatalogKey{request.tab.connection.ID, request.tab.database}) {
		return
	}
	s.completionRequest = nil
	if s.picking || s.catalog != nil || s.tabs[s.active] != request.tab || shellCursorEdit(request.tab.editor) != request.edit {
		return
	}
	s.notice = ""
	s.showCompletions(request.tab, request.edit, request.insert)
}

func (s *shellWorkspace) showCompletions(tab *shellTab, edit shellEdit, insert bool) {
	entry := s.schemas[shellCatalogKey{tab.connection.ID, tab.database}]
	var items []shellSuggestion
	if tab.connection.Engine == "mongodb" {
		items = shellMongoSuggestions(s.mongoCompletionSchema(tab, entry.schemas), edit, tab.connection.ReadOnly)
	} else {
		items = shellSQLSuggestions(tab.connection.Engine, entry.schemas, edit)
	}
	if !insert && len(items) == 1 && strings.EqualFold(items[0].label, edit.prefix) {
		s.completion = nil
		return
	}

	if len(items) == 0 {
		s.completion = nil
		if insert {
			s.notice = "No matching identifiers."
			if entry.err != nil {
				s.notice = "Could not load schema: " + terminalCell(entry.err.Error())
			}
		}
		return
	}
	if len(items) == 1 && insert {
		applyShellSuggestion(tab, edit, items[0])
		s.completion = nil
		return
	}
	s.completion = &shellCompletion{edit: edit, items: items}
}

func shellCursorEdit(editor textarea.Model) shellEdit {
	source := editor.Value()
	lines := strings.Split(source, "\n")
	line := editor.Line()
	lineInfo := editor.LineInfo()
	cursor := min(lineInfo.StartColumn+lineInfo.ColumnOffset, len([]rune(lines[line])))
	current := []rune(lines[line])
	start, end := cursor, cursor
	for start > 0 && shellIdentifierRune(current[start-1]) {
		start--
	}
	for end < len(current) && shellIdentifierRune(current[end]) {
		end++
	}
	offset := len(string(current[:start]))
	for _, line := range lines[:line] {
		offset += len(line) + 1
	}
	return shellEdit{source, line, start, end, offset, string(current[start:cursor])}
}

func shellIdentifierRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune("_$#", r)
}

func applyShellSuggestion(tab *shellTab, edit shellEdit, item shellSuggestion) {
	tab.editor.SetCursor(edit.start)
	for i := edit.start; i < edit.end; i++ {
		tab.editor, _ = tab.editor.Update(tea.KeyMsg{Type: tea.KeyDelete})
	}
	tab.editor.InsertString(item.insert)
}

type shellRelation struct {
	schema string
	table  shellTable
}

type shellReference struct {
	alias    string
	relation shellRelation
}

func shellSQLSuggestions(engineName string, schemas []shellSchema, edit shellEdit) []shellSuggestion {
	at := edit.offset + len(edit.prefix)
	if at > 0 && at <= len(edit.source) {
		colors := shellSyntaxColors(edit.source[:at])
		if colors[at-1] == "244" || colors[at-1] == "114" {
			return nil
		}
	}
	dialect := sqlguard.DialectForEngine(engineName)
	tokens, err := sqlguard.LexForCompletion(dialect, edit.source)
	if err != nil {
		return nil
	}
	var before []sqlguard.Token
	tokens = shellStatementTokens(tokens, edit.offset)
	cursor := edit.offset + len(edit.prefix)
	for _, token := range tokens {
		if token.Lower == "?" && token.Start < cursor && token.End >= cursor {
			return nil
		}
		if token.End <= edit.offset {
			before = append(before, token)
		}
	}
	var relations []shellRelation
	for _, schema := range schemas {
		for _, table := range schema.Tables {
			relations = append(relations, shellRelation{schema.Name, table})
		}
		for _, view := range schema.Views {
			relations = append(relations, shellRelation{schema.Name, view})
		}
	}
	references := referencedShellRelations(tokens, relations)
	tableContext := len(before) > 0 && shellTableKeyword(before[len(before)-1])
	var owner, ownerSchema string
	if len(before) >= 2 && before[len(before)-1].Text == "." && before[len(before)-2].Identifier {
		owner = shellTokenName(before[len(before)-2])
		tableContext = len(before) >= 3 && shellTableKeyword(before[len(before)-3])
		if len(before) >= 4 && before[len(before)-3].Text == "." && before[len(before)-4].Identifier {
			ownerSchema = shellTokenName(before[len(before)-4])
		}
	}
	quote := func(name string) string { return engine.QuoteIdentifier(engineName, name) }
	prefix := strings.ToLower(edit.prefix)
	items := make([]shellSuggestion, 0)
	seen := make(map[string]bool)
	add := func(match, label, insert, detail string) {
		if shellFuzzyMatch(strings.ToLower(match), prefix) && !seen[insert] {
			seen[insert] = true
			items = append(items, shellSuggestion{label, insert, detail})
		}
	}
	addColumns := func(relation shellRelation, qualifier string) {
		for _, column := range relation.table.Columns {
			add(column.Name, qualifier+column.Name, qualifier+quote(column.Name), relation.table.Name+" · "+column.DataType)
		}
	}
	addTables := func(schema string) {
		for _, relation := range relations {
			if schema != "" && !strings.EqualFold(relation.schema, schema) {
				continue
			}
			label, insert := relation.table.Name, quote(relation.table.Name)
			if schema == "" && relation.schema != "" && relation.schema != "default" {
				label, insert = relation.schema+"."+label, quote(relation.schema)+"."+insert
			}
			add(relation.table.Name, label, insert, "table / view")
		}
	}
	switch {
	case owner != "":
		if !tableContext {
			resolved := false
			for _, ref := range references {
				if strings.EqualFold(ref.alias, owner) || strings.EqualFold(ref.relation.table.Name, owner) {
					resolved = true
					addColumns(ref.relation, "")
				}
			}
			if !resolved {
				for _, relation := range relations {
					if strings.EqualFold(relation.table.Name, owner) && (ownerSchema == "" || strings.EqualFold(relation.schema, ownerSchema)) {
						resolved = true
						addColumns(relation, "")
					}
				}
			}
			if resolved {
				break
			}
		}
		addTables(owner)
	case tableContext:
		addTables("")
		for _, schema := range schemas {
			if schema.Name != "" && schema.Name != "default" {
				add(schema.Name, schema.Name, quote(schema.Name)+".", "schema")
			}
		}
	default:
		if edit.prefix != "" {
			for _, word := range shellSQLWords {
				add(word, word, word+" ", "keyword")
			}
		}
		if len(references) > 0 {
			counts := make(map[string]int)
			for _, ref := range references {
				for _, column := range ref.relation.table.Columns {
					counts[strings.ToLower(column.Name)]++
				}
			}
			for _, ref := range references {
				for _, column := range ref.relation.table.Columns {
					if counts[strings.ToLower(column.Name)] > 1 {
						add(column.Name, ref.alias+"."+column.Name, quote(ref.alias)+"."+quote(column.Name), ref.relation.table.Name)
					} else {
						add(column.Name, column.Name, quote(column.Name), ref.relation.table.Name+" · "+column.DataType)
					}
				}
			}
		} else {
			addTables("")
			for _, relation := range relations {
				addColumns(relation, "")
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := strings.HasPrefix(strings.ToLower(items[i].label), prefix), strings.HasPrefix(strings.ToLower(items[j].label), prefix)
		if a != b {
			return a
		}
		return strings.ToLower(items[i].label) < strings.ToLower(items[j].label)
	})
	return items
}

func shellStatementTokens(tokens []sqlguard.Token, at int) []sqlguard.Token {
	start := 0
	for i, token := range tokens {
		if token.Text != ";" || token.Depth != 0 {
			continue
		}
		if token.Start >= at {
			return tokens[start:i]
		}
		start = i + 1
	}
	return tokens[start:]
}

func shellTableKeyword(token sqlguard.Token) bool {
	if token.Quoted {
		return false
	}
	switch token.Lower {
	case "from", "join", "update", "into", "table", "view":
		return true
	}
	return false
}

func shellTokenName(token sqlguard.Token) string {
	if !token.Quoted {
		return token.Text
	}
	last := token.Text[len(token.Text)-1:]
	return strings.ReplaceAll(token.Text[1:len(token.Text)-1], last+last, last)
}

func referencedShellRelations(tokens []sqlguard.Token, relations []shellRelation) []shellReference {
	var references []shellReference
	for i, token := range tokens {
		if !shellTableKeyword(token) || i+1 >= len(tokens) || !tokens[i+1].Identifier {
			continue
		}
		j := i + 1
		var schema string
		name := shellTokenName(tokens[j])
		for j+2 < len(tokens) && tokens[j+1].Text == "." && tokens[j+2].Identifier {
			schema, name = name, shellTokenName(tokens[j+2])
			j += 2
		}
		alias := name
		j++
		if j < len(tokens) && tokens[j].Lower == "as" && !tokens[j].Quoted {
			j++
		}
		if j < len(tokens) && tokens[j].Identifier && shellAliasToken(tokens[j]) {
			alias = shellTokenName(tokens[j])
		}
		var match *shellRelation
		for k := range relations {
			relation := &relations[k]
			if strings.EqualFold(relation.table.Name, name) && (schema == "" || strings.EqualFold(relation.schema, schema)) {
				if match != nil {
					match = nil
					break
				}
				match = relation
			}
		}
		if match != nil {
			references = append(references, shellReference{alias, *match})
		}
	}
	return references
}

func shellAliasToken(token sqlguard.Token) bool {
	if token.Quoted {
		return true
	}
	switch token.Lower {
	case "where", "on", "join", "inner", "left", "right", "full", "cross", "natural", "group", "order",
		"having", "limit", "offset", "union", "except", "intersect", "set", "values", "using", "returning",
		"window", "for", "fetch", "qualify", "sample", "final", "partition", "format":
		return false
	}
	return true
}

func shellFuzzyMatch(value, prefix string) bool {
	needle := []rune(prefix)
	i := 0
	for _, r := range value {
		if i < len(needle) && r == needle[i] {
			i++
		}
	}
	return i == len(needle)
}
