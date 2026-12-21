package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLivePostgresIndexKeysIncludeAndPredicateStaySeparate(t *testing.T) {
	password := os.Getenv("ROWSET_MATRIX_POSTGRES_PASSWORD")
	if password == "" {
		t.Skip("PostgreSQL test server not configured")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	manager := NewManager()
	defer manager.Close()
	connection := Connection{ID: "index-metadata", Engine: "postgres", Host: "127.0.0.1", Port: liveSQLPort(t, "postgres", 55432), Database: "rowset_e2e", Username: "postgres", Password: password}
	table := fmt.Sprintf("rowset_indexes_%d", time.Now().UnixNano())
	if _, err := manager.Execute(ctx, connection, `CREATE TABLE public.`+table+`(id bigint PRIMARY KEY,status text,payload text)`, 0); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = manager.Execute(cleanup, connection, `DROP TABLE public.`+table, 0)
	}()
	name := table + "_partial"
	if _, err := manager.Execute(ctx, connection, `CREATE UNIQUE INDEX `+name+` ON public.`+table+`(status DESC) INCLUDE(payload) WHERE status <> ''`, 0); err != nil {
		t.Fatal(err)
	}
	schema, err := manager.Schema(ctx, connection)
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range schema.Indexes["public."+table] {
		if index.Name != name {
			continue
		}
		if len(index.Columns) != 1 || index.Columns[0] != "status DESC" || len(index.IncludedColumns) != 1 || index.IncludedColumns[0] != "payload" || !strings.Contains(index.Filter, "status") || !index.Unique || index.Primary {
			t.Fatalf("index details lost: %+v", index)
		}
		return
	}
	t.Fatal("partial index was not discovered", schema.Warnings)
}
