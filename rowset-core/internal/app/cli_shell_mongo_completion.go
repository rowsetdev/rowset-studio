package app

import (
	"encoding/json"
	"sort"
	"strings"
)

var shellMongoMethods = []string{"find", "findOne", "aggregate", "insertOne", "insertMany", "updateOne", "deleteOne", "getIndexes"}
var shellMongoChains = []string{"sort", "skip", "limit", "maxTimeMS", "pretty", "toArray"}

func shellMongoSuggestions(schemas []shellSchema, edit shellEdit, readOnly bool) []shellSuggestion {
	at := edit.offset + len(edit.prefix)
	if at > len(edit.source) {
		return nil
	}
	if at > 0 {
		colors := shellSyntaxColorsFor("mongodb", edit.source[:at])
		if colors[at-1] == "114" || colors[at-1] == "244" {
			return nil
		}
	}
	before := strings.TrimSpace(edit.source[:edit.offset])
	prefix := strings.ToLower(edit.prefix)
	var items []shellSuggestion
	add := func(label, insert, detail string) {
		if shellFuzzyMatch(strings.ToLower(label), prefix) {
			items = append(items, shellSuggestion{label, insert, detail})
		}
	}
	if before == "" {
		add("db", "db.", "database")
	}
	if before == "db." {
		for _, schema := range schemas {
			for _, table := range schema.Tables {
				insert := table.Name + "."
				if !shellMongoBareName(table.Name) || table.Name == "getCollection" {
					// Replace the already typed db. prefix when a collection needs quoting.
					quoted, _ := json.Marshal(table.Name)
					insert = "getCollection(" + string(quoted) + ")."
				}
				add(table.Name, insert, "collection")
			}
		}
		add("getCollection", "getCollection(", "collection by name")
	}
	p := mongoShellParser{text: before}
	if p.word() == "db" && p.take(".") {
		collection := p.word()
		if collection == "getCollection" {
			args, err := p.args()
			if err != nil || len(args) != 1 || json.Unmarshal(args[0], &collection) != nil {
				return items
			}
		}
		if collection != "" && p.take(".") {
			suffix := strings.TrimSpace(before[p.at:])
			if suffix == "" {
				for _, method := range shellMongoMethods {
					if readOnly && (strings.HasPrefix(method, "insert") || method == "updateOne" || method == "deleteOne") {
						continue
					}
					insert := method + "("
					if method == "getIndexes" {
						insert = method + "()"
					}
					add(method, insert, "method")
				}
			} else if strings.HasSuffix(suffix, ".") {
				base := strings.TrimSuffix(suffix, ".")
				if strings.HasPrefix(base, "find(") || strings.HasPrefix(base, "findOne(") {
					for _, method := range shellMongoChains {
						add(method, method+"(", "cursor method")
					}
				} else if strings.HasPrefix(base, "aggregate(") {
					add("maxTimeMS", "maxTimeMS(", "cursor method")
				}
			} else if strings.HasSuffix(suffix, "{") || strings.HasSuffix(suffix, ",") {
				for _, schema := range schemas {
					for _, table := range schema.Tables {
						if table.Name != collection {
							continue
						}
						for _, column := range table.Columns {
							name := column.Name
							if !shellMongoBareName(name) {
								quoted, _ := json.Marshal(name)
								name = string(quoted)
							}
							add(column.Name, name+": ", column.DataType)
						}
					}
				}
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := strings.HasPrefix(strings.ToLower(items[i].label), prefix), strings.HasPrefix(strings.ToLower(items[j].label), prefix)
		if a != b {
			return a
		}
		return items[i].label < items[j].label
	})
	return items
}

func shellMongoBareName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '$' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

type shellMongoFieldKey struct{ connection, database, collection string }

func (s *shellWorkspace) rememberMongoFields(tab *shellTab, result cliResult) {
	if tab.connection.Engine != "mongodb" || result.completionCollection == "" || len(result.completionFields) == 0 {
		return
	}
	if s.mongoFields == nil {
		s.mongoFields = map[shellMongoFieldKey][]string{}
	}
	key := shellMongoFieldKey{tab.connection.ID, tab.database, result.completionCollection}
	seen := map[string]bool{}
	for _, name := range s.mongoFields[key] {
		seen[name] = true
	}
	for _, name := range result.completionFields {
		if !seen[name] {
			s.mongoFields[key] = append(s.mongoFields[key], name)
			seen[name] = true
		}
	}
}

// MongoDB has no declared columns. Offer the standard _id and fields the
// user's governed queries have already returned; never sample documents in
// the background simply to populate completion.
func (s *shellWorkspace) mongoCompletionSchema(tab *shellTab, schemas []shellSchema) []shellSchema {
	result := append([]shellSchema(nil), schemas...)
	for i, schema := range result {
		result[i].Tables = append([]shellTable(nil), schema.Tables...)
		for j, table := range result[i].Tables {
			columns := []shellColumn{{Name: "_id", DataType: "document id"}}
			seen := map[string]bool{"_id": true}
			for _, column := range table.Columns {
				if column.Name != "document" && !seen[column.Name] {
					columns = append(columns, column)
					seen[column.Name] = true
				}
			}
			for _, name := range s.mongoFields[shellMongoFieldKey{tab.connection.ID, tab.database, table.Name}] {
				if !seen[name] {
					columns = append(columns, shellColumn{Name: name, DataType: "observed field"})
					seen[name] = true
				}
			}
			result[i].Tables[j].Columns = columns
		}
	}
	return result
}
