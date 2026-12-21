package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
)

const shellObjectFixture = `{"schemas":[{"name":"sales","tables":[{"name":"orders","columns":[{"name":"id","dataType":"bigint","nullable":false,"pk":true,"default":"42","comment":"Identity"},{"name":"customer_id","dataType":"bigint","nullable":true,"references":"sales.customers.id"}],"indexes":[{"name":"orders_pkey","columns":["id"],"unique":true,"primary":true},{"name":"paid_orders","columns":["customer_id DESC"],"includedColumns":["id"],"filter":"status = 'paid'","unique":false}]}]},{"name":"archive","tables":[{"name":"orders","columns":[]}]}],"warnings":["Some optional metadata is unavailable"]}`

func TestShellObjectCommandsPreserveMetadataAndRequireUnambiguousNames(t *testing.T) {
	schemaCalls := 0
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Query().Get("database") != "warehouse" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		if strings.HasSuffix(r.URL.Path, "/ddl") {
			if r.URL.Query().Get("schema") != "sales" || r.URL.Query().Get("name") != "orders" || r.URL.Query().Get("kind") != "table" {
				t.Fatal(r.URL)
			}
			return shellTestResponse(200, `{"sql":"CREATE TABLE sales.orders (\n  id bigint\n);"}`), nil
		}
		schemaCalls++
		return shellTestResponse(200, shellObjectFixture), nil
	})}}
	connection := cliConnection{ID: "db", Engine: "postgres", Database: "warehouse"}
	result, err := session.query(t.Context(), connection, "", `\d sales.orders`, 100)
	if err != nil || result.RowCount != 2 || result.Rows[0][3] != true || result.Rows[1][4] != "sales.customers.id" || result.PolicyNotice == "" {
		t.Fatalf("describe lost metadata: %+v %v", result, err)
	}
	result, err = session.query(t.Context(), connection, "", `\indexes "sales"."orders"`, 100)
	if err != nil || result.RowCount != 2 || result.Rows[0][5] != true || result.Rows[1][6] != "id" || result.Rows[1][7] != "status = 'paid'" {
		t.Fatalf("indexes lost metadata: %+v %v", result, err)
	}
	result, err = session.query(t.Context(), connection, "", `\ddl sales.orders`, 100)
	if err != nil || !strings.Contains(result.displayText, "\n  id bigint\n") {
		t.Fatalf("DDL should keep line breaks: %+v %v", result, err)
	}
	if _, err := session.query(t.Context(), connection, "", `\d orders`, 100); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal("ambiguous object silently chosen", err)
	}
	before := schemaCalls
	if _, err := session.query(t.Context(), connection, "", `\d orders; DROP TABLE orders`, 100); err == nil || schemaCalls != before {
		t.Fatal("invalid metadata argument sent to server")
	}
	result, err = session.query(t.Context(), connection, "", `\di`, 100)
	if err != nil || result.RowCount != 2 {
		t.Fatal("bare index listing failed", err)
	}
}

func TestCatalogIndexResponsesFollowLogicalObjectAndIgnoreOlderLoads(t *testing.T) {
	calls := 0
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(*http.Request) (*http.Response, error) {
		calls++
		return shellTestResponse(200, fmt.Sprintf(`{"indexes":[{"name":"index_%d","key":{"status":1}}]}`, calls)), nil
	})}}
	shell := newShellWorkspace(t.Context(), session, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Engine: "mongodb"}, "warehouse")
	shell.openCatalog(shell.tabs[0])
	catalog := shell.catalog
	catalog.level, catalog.database, catalog.indexes = 3, "warehouse", true
	catalog.schema = &shellSchema{Name: "warehouse"}
	catalog.table = &shellTable{Name: "orders"}
	pending := shell.loadCatalogIndexes()
	shell.refreshCatalogObject(shellCatalogKey{"db", "warehouse"}, shellSchemaEntry{schemas: []shellSchema{{Name: "warehouse", Tables: []shellTable{{Name: "orders"}}}}})
	shell.Update(pending())
	if catalog.indexesLoading || !catalog.indexesLoaded || len(catalog.mongoIndexes) != 1 {
		t.Fatal("schema refresh stranded a load for the same logical object")
	}
	older := shell.loadCatalogIndexes()()
	catalog.indexesLoading = false // Leaving and reopening a table starts a fresh load.
	newer := shell.loadCatalogIndexes()()
	shell.Update(newer)
	shell.Update(older)
	if catalog.mongoIndexes[0].name != "index_3" {
		t.Fatal("an older response replaced refreshed indexes")
	}
}

func TestCatalogFilterPreservesNamesAndReturnsToSelectedParent(t *testing.T) {
	shell := newShellWorkspace(t.Context(), nil, nil, "table", 100)
	shell.addTab(cliConnection{ID: "db", Engine: "postgres"}, "warehouse")
	shell.openCatalog(shell.tabs[0])
	catalog := shell.catalog
	catalog.level, catalog.database = 2, "warehouse"
	catalog.schema = &shellSchema{Name: "satış", Tables: []shellTable{{Name: "Customers"}, {Name: "Siparişler", Columns: []shellColumn{{Name: "müşteri_id", DataType: "integer", PK: true}}, Indexes: []engine.Index{{Name: "ix_paid", Columns: []string{"müşteri_id"}}}}}}
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("SIPARIS")})
	if !catalog.searching || len(shell.catalogItems()) != 1 || shell.catalogItems()[0].name != "Siparişler" {
		t.Fatal("diacritic-insensitive filtering lost the original object name")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if catalog.level != 3 || catalog.table.Name != "Siparişler" || catalog.filter.Value() != "" || catalog.searching {
		t.Fatal("Enter did not browse the filtered object")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("musteri")})
	if len(shell.catalogItems()) != 1 {
		t.Fatal("column filter failed")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if shell.catalog == nil || catalog.searching || catalog.filter.Value() != "" {
		t.Fatal("first Escape should clear search, not close the catalog")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyTab})
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	shell.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("paid")})
	if items := shell.catalogItems(); len(items) != 1 || items[0].name != "ix_paid" {
		t.Fatal("index filter failed", items)
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if catalog.filter.Value() != "" {
		t.Fatal("Ctrl+L should clear the filter")
	}
	shell.Update(tea.KeyMsg{Type: tea.KeyEsc})
	shell.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if catalog.level != 2 || shell.catalogItems()[catalog.choice].name != "Siparişler" {
		t.Fatal("parent navigation lost the selected table")
	}
}

func TestShellObjectNamesKeepQuotedDotsAndEscapedQuotes(t *testing.T) {
	names, err := shellObjectName("postgres", `"sales.area"."order""items"`)
	if err != nil || len(names) != 2 || shellTokenName(names[0]) != "sales.area" || shellTokenName(names[1]) != `order"items` {
		t.Fatal(names, err)
	}
	names, err = shellObjectName("mysql", "`shop`.`order``items`")
	if err != nil || shellTokenName(names[1]) != "order`items" {
		t.Fatal(names, err)
	}
}

func TestMongoNativeAndGenericIndexCommandsUseReadOnlyCollectionEndpoint(t *testing.T) {
	calls := 0
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/documents/indexes") || r.URL.Query().Get("collection") != "order-items" || r.URL.Query().Get("database") != "shop" {
			t.Fatalf("unexpected index request: %s %s", r.Method, r.URL)
		}
		return shellTestResponse(200, `{"indexes":[{"name":"status_idx","v":2,"key":{"status":1,"total":-1},"unique":true,"expireAfterSeconds":60,"partialFilterExpression":{"status":"paid"}}]}`), nil
	})}}
	for _, command := range []string{`db.getCollection('order-items').getIndexes()`, `\indexes "order-items"`} {
		result, err := session.query(t.Context(), cliConnection{ID: "db", Engine: "mongodb"}, "shop", command, 100)
		if err != nil || result.RowCount != 1 || result.Rows[0][0] != "status_idx" || !strings.Contains(cliCellText(result.Rows[0][2]), "partialFilterExpression") {
			t.Fatalf("Mongo indexes: %+v, %v", result, err)
		}
	}
	if calls != 2 {
		t.Fatal("indexes should load only for the selected collection")
	}
	if _, _, err := parseMongoShell(`db.orders.getIndexes({})`); err == nil {
		t.Fatal("getIndexes accepted an argument")
	}
}

func TestCatalogSwitchesBetweenColumnsAndCompleteIndexDetails(t *testing.T) {
	shell := newShellWorkspace(context.Background(), nil, nil, "table", 100)
	shell.addTab(cliConnection{Engine: "postgres"}, "")
	table := shellTable{Name: "orders", Columns: []shellColumn{{Name: "id", DataType: "bigint", PK: true}}, Indexes: []engine.Index{{Name: "idx", Columns: []string{"id DESC"}, IncludedColumns: []string{"note"}, Filter: "id > 0", Unique: true}}}
	shell.catalog = &shellCatalogBrowser{tab: shell.tabs[0], table: &table, schema: &shellSchema{Name: "public"}, level: 3}
	shell.handleCatalogKey("tab")
	items := shell.catalogItems()
	if len(items) != 1 || items[0].name != "idx" || !strings.Contains(items[0].detail, "INCLUDE (note)") || !strings.Contains(items[0].detail, "WHERE id > 0") {
		t.Fatal(items)
	}
	shell.handleCatalogKey("tab")
	if items := shell.catalogItems(); len(items) != 1 || items[0].name != "id" || !strings.Contains(items[0].detail, "PK") {
		t.Fatal(items)
	}
	key := shellCatalogKey{shell.tabs[0].connection.ID, ""}
	shell.refreshCatalogObject(key, shellSchemaEntry{schemas: []shellSchema{{Name: "public", Tables: []shellTable{{Name: "orders", Columns: []shellColumn{{Name: "added"}}}}}}})
	if shell.catalog.level != 3 || shell.catalog.table.Columns[0].Name != "added" {
		t.Fatal("refresh lost the selected object or kept stale columns")
	}
	shell.refreshCatalogObject(key, shellSchemaEntry{})
	if shell.catalog.level != 1 || shell.catalog.table != nil {
		t.Fatal("dropped table remained in catalog")
	}
}
