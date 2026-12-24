package sqlguard

import "testing"

// TestStatementsThatPassedAsSomethingSafer pins statements that were read as
// safer than they are and so got past a guardrail.
func TestStatementsThatPassedAsSomethingSafer(t *testing.T) {
	cases := []struct {
		dialect Dialect
		sql     string
		kind    Kind
	}{
		// A PRAGMA that sets something writes the database file.
		{DialectGeneric, "PRAGMA user_version = 99", DDL},
		{DialectGeneric, "PRAGMA main.user_version=7", DDL},
		{DialectGeneric, "PRAGMA journal_mode(OFF)", DDL},
		{DialectGeneric, "PRAGMA wal_checkpoint", DDL},
		{DialectGeneric, "PRAGMA enable_profiling", Session},
		// ... and the reading ones stay reads.
		{DialectGeneric, "PRAGMA table_info(orders)", Select},
		{DialectGeneric, "PRAGMA main.index_list('orders')", Select},
		{DialectGeneric, "PRAGMA user_version", Select},
		// SQL Server needs no semicolon between statements.
		{DialectMSSQL, "SELECT 1 DELETE FROM orders", Delete},
		{DialectMSSQL, "SELECT 1\nGO\nDELETE FROM orders", Delete},
		{DialectMSSQL, "DECLARE @n int DELETE FROM orders WHERE id = @n", Delete},
		{DialectMSSQL, "PRINT 'x' DROP TABLE orders", DDL},
		{DialectMSSQL, "SELECT 1 EXEC sp_who", DDL},
		{DialectMSSQL, "DECLARE c CURSOR FOR SELECT id FROM orders FOR UPDATE OF status", Session},
		{DialectMSSQL, "SELECT [delete], [update] FROM audit", Select},
		{DialectMSSQL, "DECLARE @t TABLE (a int) INSERT INTO @t VALUES (1)", Session},
		// Pass-through rowsets run their text on another server.
		{DialectMSSQL, "SELECT * FROM OPENQUERY(remote, 'DELETE FROM t')", DDL},
		{DialectMSSQL, "SELECT * FROM OPENROWSET('MSOLEDBSQL', 'x', 'SELECT 1')", DDL},
	}
	for _, test := range cases {
		info, err := ParseDialect(test.dialect, test.sql)
		if err != nil || info.Kind != test.kind {
			t.Errorf("%s %q: kind %s, error %v; want %s", test.dialect, test.sql, info.Kind, err, test.kind)
		}
	}
}

func TestConstantWhereDoesNotScopeAWrite(t *testing.T) {
	unscoped := []string{
		"DELETE FROM t WHERE 1", "DELETE FROM t WHERE 'x'", "DELETE FROM t WHERE 1 AND 1",
		"DELETE FROM t WHERE id > 0 OR 1", "DELETE FROM t WHERE ((1))", "DELETE FROM t WHERE NULL IS NULL",
		"DELETE FROM t WHERE 'a' LIKE '%'", "UPDATE t SET a = 1 WHERE 1 BETWEEN 0 AND 2",
		"DELETE FROM t WHERE coalesce(1, 1) = 1", "DELETE FROM t WHERE EXISTS (SELECT 1)",
		"DELETE FROM t WHERE @all = 1",
	}
	for _, sql := range unscoped {
		for _, dialect := range []Dialect{DialectGeneric, DialectPostgres, DialectMySQL, DialectMSSQL} {
			info, err := ParseDialect(dialect, sql)
			if err != nil || info.HasWhere {
				t.Errorf("%s %q: HasWhere %v, error %v; want an unscoped write", dialect, sql, info.HasWhere, err)
			}
		}
	}
	scoped := []string{
		"DELETE FROM t WHERE id = 1", "DELETE FROM t WHERE id IN (SELECT id FROM u)", "DELETE FROM t WHERE 1 = 0",
		"DELETE FROM t WHERE created_at < current_date - 30", "UPDATE t SET a = 1 WHERE \"id\" = $1",
		"DELETE FROM t WHERE status = 'old' OR 1 = 0", "DELETE FROM t WHERE lower(name) LIKE 'a%'",
	}
	for _, sql := range scoped {
		info, err := ParseDialect(DialectPostgres, sql)
		if err != nil || !info.HasWhere {
			t.Errorf("%q: HasWhere %v, error %v; want a scoped write", sql, info.HasWhere, err)
		}
	}
}

func TestLiftsReadOnly(t *testing.T) {
	lifts := []string{
		"SET default_transaction_read_only = off", "SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE",
		"SET TRANSACTION READ WRITE", "SET transaction_read_only = 0", "SET SESSION tx_read_only = 0",
		"SET @@session.transaction_read_only = 0", "PRAGMA query_only = 0", "RESET default_transaction_read_only",
		"BEGIN; SET TRANSACTION READ WRITE; SELECT f(); COMMIT",
	}
	for _, sql := range lifts {
		if info, _ := ParseDialect(DialectGeneric, sql); !info.LiftsReadOnly {
			t.Errorf("%q: LiftsReadOnly false", sql)
		}
	}
	for _, sql := range []string{"SET search_path = app", "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE", "SELECT read_only FROM settings", "SET statement_timeout = 0"} {
		if info, _ := ParseDialect(DialectGeneric, sql); info.LiftsReadOnly {
			t.Errorf("%q: LiftsReadOnly true", sql)
		}
	}
}

func TestSessionLocksNeedTheirOwnConnection(t *testing.T) {
	for _, sql := range []string{"SELECT pg_advisory_lock(1)", "SELECT pg_try_advisory_lock(42)", "SELECT GET_LOCK('job', 10)"} {
		if info, _ := ParseDialect(DialectGeneric, sql); !info.TouchesSession || info.Kind != Select {
			t.Errorf("%q: TouchesSession %v kind %s", sql, info.TouchesSession, info.Kind)
		}
	}
	if info, _ := ParseDialect(DialectPostgres, "SELECT pg_advisory_xact_lock(1)"); info.TouchesSession {
		t.Error("a transaction-level lock ends with its statement")
	}
	if info, _ := ParseDialect(DialectPostgres, "SELECT pg_read_file('/etc/hostname')"); info.Kind != DDL {
		t.Errorf("pg_read_file: %s", info.Kind)
	}
}

func TestFromInsideAFunctionNamesNoTable(t *testing.T) {
	info, err := ParseDialect(DialectPostgres, "DELETE FROM t WHERE extract(year FROM created) < 2020 AND substring(name FROM 2) = 'x'")
	if err != nil || len(info.Tables) != 1 || info.Tables[0].Name != "t" {
		t.Fatalf("tables %#v, error %v", info.Tables, err)
	}
	if info, _ := ParseDialect(DialectPostgres, "SELECT * FROM a WHERE id IN (SELECT id FROM b)"); len(info.Tables) != 2 {
		t.Fatalf("subquery table lost: %#v", info.Tables)
	}
}

func TestClickHouseMutationsOfEveryRow(t *testing.T) {
	cases := map[string]Kind{
		"ALTER TABLE t DELETE WHERE 1": Delete, "ALTER TABLE t UPDATE a = 1 WHERE 1 = 1": Update,
		"ALTER TABLE t DELETE IN PARTITION 1 WHERE true": Delete, "SELECT 1; ALTER TABLE t DELETE WHERE 1": Delete,
	}
	for sql, kind := range cases {
		if info, err := ParseDialect(DialectGeneric, sql); err != nil || !info.LacksWhere(kind) {
			t.Errorf("%q: unscoped %v, error %v", sql, info.Unscoped, err)
		}
	}
	for _, sql := range []string{"ALTER TABLE t DELETE WHERE id = 1", "ALTER TABLE t UPDATE a = 1 WHERE id = 1", "ALTER TABLE t ADD CONSTRAINT f FOREIGN KEY (a) REFERENCES u ON DELETE CASCADE ON UPDATE CASCADE", "ALTER TABLE t ADD COLUMN update Int32"} {
		if info, _ := ParseDialect(DialectGeneric, sql); info.LacksWhere(Delete) || info.LacksWhere(Update) {
			t.Errorf("%q: unscoped %v", sql, info.Unscoped)
		}
	}
}
