package api

import (
	"strings"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

func TestBackupTargetOf(t *testing.T) {
	cases := []struct {
		sql, kind, table, where string
	}{
		{"UPDATE orders SET total = 1 WHERE id = 5", "update", "orders", "id = 5"},
		{"update public.orders set total = total * 2 where status in ('a', 'b') returning id", "update", "orders", "status in ('a', 'b')"},
		{"DELETE FROM orders WHERE created_at < '2020-01-01' ORDER BY id LIMIT 10", "delete", "orders", "created_at < '2020-01-01'"},
		{"DELETE FROM orders WHERE id IN (SELECT id FROM orders WHERE total = 0);", "delete", "orders", "id IN (SELECT id FROM orders WHERE total = 0)"},
		{"DELETE FROM orders", "delete", "orders", "1=1"},
		{"delete from public.orders;", "delete", "orders", "1=1"},
		// An arbitrary slice of the table: the rows read here are not the
		// rows the engine removes, so putting them back would collide.
		{"DELETE FROM orders LIMIT 5", "", "", ""},
		{"DELETE FROM orders ORDER BY id LIMIT 5", "", "", ""},
		{"UPDATE orders SET total = 0", "", "", ""},
		{"DELETE orders WHERE id = 1", "", "", ""},
		{"UPDATE o SET total = 0 FROM orders o JOIN customers c ON c.id = o.customer_id WHERE c.id = 1", "", "", ""},
		{"DELETE FROM orders USING customers WHERE orders.customer_id = customers.id", "", "", ""},
		{"WITH x AS (SELECT 1) UPDATE orders SET total = 0 WHERE id = 1", "", "", ""},
		{"SELECT * FROM orders WHERE id = 1", "", "", ""},
	}
	for _, test := range cases {
		info, err := sqlguard.Parse(test.sql)
		if err != nil {
			t.Fatalf("%s: %v", test.sql, err)
		}
		target, ok := backupTargetOf(info)
		if ok != (test.kind != "") {
			t.Fatalf("%s: ok = %v, target %+v", test.sql, ok, target)
		}
		if ok && (target.kind != test.kind || target.table != test.table || target.where != test.where) {
			t.Fatalf("%s: got %+v", test.sql, target)
		}
	}
}

func TestRestoreSQL(t *testing.T) {
	payload := rowBackupPayload{
		Statement: "UPDATE orders SET total = 0 WHERE id = 7",
		Columns:   []string{"id", "note", "total"},
		Key:       []string{"id"},
		Rows:      [][]backupValue{{{Kind: "num", Value: "7"}, {Kind: "text", Value: "it's"}, {Kind: "null"}}},
	}
	item := store.RowBackup{Table: "orders", Schema: "public", Kind: "update", Rows: 1}
	got := restoreSQL("postgres", item, payload)
	if !strings.Contains(got, `UPDATE "public"."orders" SET "note" = 'it''s', "total" = NULL WHERE "id" = 7;`) {
		t.Fatalf("update restore:\n%s", got)
	}
	item.Kind, item.Schema = "delete", ""
	got = restoreSQL("mssql", item, payload)
	if !strings.Contains(got, "INSERT INTO [orders] ([id], [note], [total]) VALUES\n  (7, N'it''s', NULL);") {
		t.Fatalf("delete restore:\n%s", got)
	}
	got = restoreSQL("mysql", item, rowBackupPayload{Columns: []string{"flag", "data"}, Rows: [][]backupValue{{{Kind: "bool", Value: "true"}, {Kind: "bytes", Value: "00ff"}}}})
	if !strings.Contains(got, "(1, X'00ff');") {
		t.Fatalf("mysql restore:\n%s", got)
	}
}

// What an UPDATE writes decides what the backup reads. Anything the SET list
// cannot be read from column by column falls back to the whole row, because
// keeping too much is recoverable and keeping too little is not.
func TestBackupReadsTheColumnsAnUpdateWrites(t *testing.T) {
	key := []string{"id"}
	for _, test := range []struct {
		name, engine, sql, want string
	}{
		{"one column", "postgres", "UPDATE orders SET name = 'x' WHERE id = 1", `"id", name`},
		{"several columns", "postgres", "UPDATE orders SET name = 'x', amount = 2 WHERE id = 1", `"id", name, amount`},
		{"values with commas and parentheses", "postgres",
			"UPDATE orders SET name = concat(a, b), amount = CASE WHEN c IN (1, 2) THEN 3 ELSE 4 END WHERE id = 1", `"id", name, amount`},
		{"the same column twice", "postgres", "UPDATE orders SET name = 'x', name = 'y' WHERE id = 1", `"id", name`},
		{"quoted column keeps its case", "postgres", `UPDATE orders SET "Name" = 'x' WHERE id = 1`, `"id", "Name"`},
		{"table-qualified column", "mysql", "UPDATE orders SET orders.name = 'x' WHERE id = 1", "`id`, name"},
		{"backquoted column", "mysql", "UPDATE orders SET `name` = 'x' WHERE id = 1", "`id`, `name`"},
		{"bracketed column", "mssql", "UPDATE orders SET [name] = N'x' WHERE id = 1", "[id], [name]"},
		{"a key column is written", "postgres", "UPDATE orders SET id = 2, name = 'x' WHERE id = 1", "*"},
		{"a list Rowset cannot read", "postgres", "UPDATE orders SET (name, amount) = (SELECT 'x', 2) WHERE id = 1", "*"},
		{"subquery in the value", "postgres", "UPDATE orders SET amount = (SELECT max(amount) FROM orders) WHERE id = 1", `"id", amount`},
		{"a delete keeps the whole row", "postgres", "DELETE FROM orders WHERE id = 1", "*"},
		{"a dot inside a quoted name", "postgres", `UPDATE orders SET "a.b" = 1 WHERE id = 1`, `"id", "a.b"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			info, err := sqlguard.ParseDialect(sqlguard.DialectForEngine(test.engine), test.sql)
			if err != nil {
				t.Fatal(err)
			}
			plan, ok := backupTargetOf(info)
			if !ok {
				t.Fatalf("%q is not a backed-up statement", test.sql)
			}
			if got := backupSelectList(test.engine, plan, info, key, nil); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

// Every key column is read, in key order, so the restore can find the row.
func TestBackupReadsEveryKeyColumn(t *testing.T) {
	info, err := sqlguard.Parse("UPDATE orders SET name = 'x' WHERE tenant = 1 AND id = 2")
	if err != nil {
		t.Fatal(err)
	}
	plan, ok := backupTargetOf(info)
	if !ok {
		t.Fatal("not a backed-up statement")
	}
	if got := backupSelectList("postgres", plan, info, []string{"tenant", "id"}, nil); got != `"tenant", "id", name` {
		t.Fatalf("got %q", got)
	}
	// A column the engine rewrites on its own is read as well, once.
	if got := backupSelectList("mysql", plan, info, []string{"id"}, []string{"touched", "name"}); got != "`id`, name, `touched`" {
		t.Fatalf("got %q", got)
	}
}

func TestAssignedColumnsRefusesWhatItCannotRead(t *testing.T) {
	for _, sql := range []string{
		"UPDATE orders SET (name, amount) = (SELECT 'x', 2) WHERE id = 1",
		"UPDATE orders SET 1 = 1 WHERE id = 1",
	} {
		info, err := sqlguard.Parse(sql)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := assignedColumns(info); ok {
			t.Fatalf("%q was read as a plain SET list", sql)
		}
	}
	info, err := sqlguard.Parse("UPDATE orders SET name = 'x', amount = 2 WHERE id = 1")
	if err != nil {
		t.Fatal(err)
	}
	names, written, ok := assignedColumns(info)
	if !ok || len(names) != 2 || names[0] != "name" || names[1] != "amount" || written[0] != "name" {
		t.Fatalf("names=%v written=%v ok=%v", names, written, ok)
	}
}

func TestRowSizeCountsWhatActuallyGrows(t *testing.T) {
	text := strings.Repeat("a", 4096)
	row := []any{int64(1), nil, []byte(text), text, 3.5}
	got := rowSize(row)
	want := int64(16 + 0 + 4096 + 4096 + 16)
	if got != want {
		t.Fatalf("rowSize = %d, want %d", got, want)
	}
}

func TestTheBackupBudgetIsReachedByLargeRowsLongBeforeTheRowLimit(t *testing.T) {
	// A table whose rows hold 64 KB each: a hundred thousand of them would be
	// allowed by the row limit alone, so the byte budget is what stops it.
	row := []any{int64(1), strings.Repeat("x", 64<<10)}
	var held int64
	count := 0
	for held <= rowBackupBytes {
		held += rowSize(row)
		count++
	}
	if count >= rowBackupLimit {
		t.Fatalf("the budget was only reached after %d rows, so the row limit would stop it first", count)
	}
}

func TestVolatileWhereIsNotBackedUp(t *testing.T) {
	for _, where := range []string{"id IN (SELECT id FROM t ORDER BY random() LIMIT 2)", "rand() < 0.1", "id = (SELECT TOP 1 id FROM t ORDER BY NEWID())", "ts < clock_timestamp()", "id IN (SELECT id FROM t TABLESAMPLE SYSTEM (1))"} {
		if !volatileWhere("postgres", where) {
			t.Errorf("%q: want volatile", where)
		}
	}
	for _, where := range []string{"id = 1", "created_at < now() - interval '30 days'", "id IN (SELECT id FROM u WHERE flag)", "\"limit\" > 3", "name = 'random()'"} {
		if volatileWhere("postgres", where) {
			t.Errorf("%q: want stable", where)
		}
	}
}

func TestBackupCountDiffers(t *testing.T) {
	if !backupCountDiffers("postgres", sqlguard.Delete, int64(3), 4) || backupCountDiffers("postgres", sqlguard.Delete, int64(3), 3) {
		t.Fatal("postgres delete counts")
	}
	// MySQL reports only the rows an UPDATE actually changed.
	if backupCountDiffers("mysql", sqlguard.Update, int64(3), 1) || !backupCountDiffers("mysql", sqlguard.Update, int64(3), 4) {
		t.Fatal("mysql update counts")
	}
	if !backupCountDiffers("mysql", sqlguard.Delete, int64(0), 2) {
		t.Fatal("a backup that read nothing before a delete that removed rows")
	}
}
