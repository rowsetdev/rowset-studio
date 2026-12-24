//go:build cgo

package engine

import (
	"context"
	"path/filepath"
	"testing"
)

func TestDuckDBMacrosSequencesAndTypes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "objects.duckdb")
	db, err := openDuckDB(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE SEQUENCE ids START 5; CREATE TYPE mood AS ENUM ('ok','it''s bad'); CREATE MACRO add_tax(amount, rate) AS amount * (1 + rate); CREATE MACRO top_items(n) AS TABLE SELECT * FROM range(n)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager()
	defer m.Close()
	c := Connection{ID: "duckdb-objects", Engine: "duckdb", Database: path}
	ctx := context.Background()
	schema, err := m.Schema(ctx, c)
	if err != nil || len(schema.Warnings) > 0 {
		t.Fatalf("schema: %v %v", err, schema.Warnings)
	}
	want := []Routine{{Schema: "main", Name: "add_tax", Kind: "function", Arguments: "amount, rate"}, {Schema: "main", Name: "top_items", Kind: "function", Arguments: "n", Table: true}}
	if len(schema.Routines) != 2 || schema.Routines[0] != want[0] || schema.Routines[1] != want[1] {
		t.Fatalf("routines: %#v", schema.Routines)
	}
	if len(schema.Sequences) != 1 || len(schema.Objects) != 1 || schema.Objects[0].Detail != "enum: ok, it's bad" {
		t.Fatalf("objects: %#v %#v", schema.Sequences, schema.Objects)
	}
	// Every definition must be a statement that runs as it is shown.
	copyPath := filepath.Join(t.TempDir(), "copy.duckdb")
	target, err := openDuckDB(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	for _, object := range [][2]string{{"sequence", "ids"}, {"type", "mood"}, {"function", "add_tax"}, {"function", "top_items"}} {
		ddl, err := m.ObjectDDL(ctx, c, object[0], "main", object[1])
		if err != nil {
			t.Fatalf("%v: %v", object, err)
		}
		if _, err := target.Exec(ddl); err != nil {
			t.Fatalf("%v: %q: %v", object, ddl, err)
		}
	}
	if _, err := m.ObjectDDL(ctx, c, "function", "main", "missing"); err == nil {
		t.Fatal("a missing function must be an error")
	}
}
