package app

import (
	"strings"
	"testing"
)

func TestMongoNativeSuggestionsAndColors(t *testing.T) {
	schemas := []shellSchema{{Name: "demo", Tables: []shellTable{{Name: "orders", Columns: []shellColumn{{Name: "city", DataType: "string"}, {Name: "customer name", DataType: "string"}}}, {Name: "order-items"}}}}
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "mongodb"}, "")
	tab := shell.tabs[0]
	shell.focus()
	for _, test := range []struct{ source, label, insert string }{
		{"db.or", "orders", "orders."},
		{"db.orderi", "order-items", `getCollection("order-items").`},
		{"db.orders.fi", "find", "find("},
		{`db.getCollection("orders").getI`, "getIndexes", "getIndexes()"},
		{"db.orders.find({ci", "city", "city: "},
		{"db.orders.find({cust", "customer name", `"customer name": `},
		{"db.orders.find({}).li", "limit", "limit("},
	} {
		tab.editor.SetValue(test.source)
		items := shellMongoSuggestions(schemas, shellCursorEdit(tab.editor), false)
		var found *shellSuggestion
		for i := range items {
			if items[i].label == test.label {
				found = &items[i]
				break
			}
		}
		if found == nil || found.insert != test.insert {
			t.Fatal(test, items)
		}
		if test.label == "order-items" {
			applyShellSuggestion(tab, shellCursorEdit(tab.editor), *found)
			if tab.editor.Value() != `db.getCollection("order-items").` {
				t.Fatal(tab.editor.Value())
			}
		}
	}
	tab.editor.SetValue("db.orders.")
	for _, item := range shellMongoSuggestions(schemas, shellCursorEdit(tab.editor), true) {
		if strings.HasPrefix(item.label, "insert") || item.label == "updateOne" || item.label == "deleteOne" {
			t.Fatal("read-only write suggestion", item)
		}
	}
	for _, source := range []string{`db.orders.find({city:"İsta`, `db.orders.find({}) // ord`} {
		tab.editor.SetValue(source)
		if len(shellMongoSuggestions(schemas, shellCursorEdit(tab.editor), false)) != 0 {
			t.Fatal("suggested inside string/comment", source)
		}
	}
	source := `db.orders.find({city: "İstanbul", total: {$gt: 42}}).limit(5)`
	colors := shellSyntaxColorsFor("mongodb", source)
	for _, test := range []struct{ word, color string }{{"find", "141"}, {"İstanbul", "114"}, {"42", "215"}, {"limit", "141"}} {
		at := strings.Index(source, test.word)
		if colors[at] != test.color {
			t.Fatal(test, colors[at])
		}
	}
}

func TestMongoFieldCompletionOnlyUsesObservedResultsAndKeepsMetadataImmutable(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{ID: "mongo", Engine: "mongodb"}, "one")
	tab := shell.tabs[0]
	schema := []shellSchema{{Tables: []shellTable{{Name: "orders", Columns: []shellColumn{{Name: "document", DataType: "BSON"}}}}}}
	shell.rememberMongoFields(tab, cliResult{completionCollection: "orders", completionFields: []string{"city", "_id"}})
	columns := shell.mongoCompletionSchema(tab, schema)[0].Tables[0].Columns
	if len(columns) != 2 || columns[1].Name != "city" || schema[0].Tables[0].Columns[0].Name != "document" {
		t.Fatal(columns, schema)
	}
	tab.database = "two"
	if columns := shell.mongoCompletionSchema(tab, schema)[0].Tables[0].Columns; len(columns) != 1 {
		t.Fatal("fields leaked across databases", columns)
	}
}
