package policy

import (
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
	"testing"
)

func statement(t *testing.T, sql string) sqlguard.Info {
	t.Helper()
	value, err := sqlguard.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestGuardrailsMatchLegacySemantics(t *testing.T) {
	for _, role := range []string{"admin", "developer"} {
		got := Evaluate(Input{Statement: statement(t, "update users set active=false"), Role: role, Disabled: map[string]bool{}, Enabled: map[string]bool{}})
		if got.Effect != Deny || got.PolicyID != "deny_update_without_where" {
			t.Fatalf("role %s bypassed: %#v", role, got)
		}
	}
	constant := Evaluate(Input{Statement: statement(t, "select 1"), Disabled: map[string]bool{}, Enabled: map[string]bool{}})
	if constant.Effect != Allow {
		t.Fatalf("constant select denied: %#v", constant)
	}
}

func TestReadOnlyWriteRunsOnlyOnceCleared(t *testing.T) {
	direct := Evaluate(Input{Statement: statement(t, "delete from users where id=1"), ReadOnly: true, Disabled: map[string]bool{}, Enabled: map[string]bool{}})
	if direct.Effect != Deny || direct.PolicyID != "read_only_role" {
		t.Fatalf("direct read-only write was not denied: %#v", direct)
	}
	cleared := Evaluate(Input{Statement: statement(t, "delete from users where id=1"), ReadOnly: true, Cleared: true, Disabled: map[string]bool{}, Enabled: map[string]bool{}})
	if cleared.Effect != Allow {
		t.Fatalf("cleared exact write was not allowed: %#v", cleared)
	}
}

func TestUnclassifiedDenialIsOptIn(t *testing.T) {
	base := Input{Statement: statement(t, "WAITFOR DELAY '00:00:01'"), Disabled: map[string]bool{}, Enabled: map[string]bool{}}
	if got := Evaluate(base); got.Effect != Allow {
		t.Fatalf("default-off policy denied statement: %#v", got)
	}
	base.Enabled["deny_unclassified"] = true
	if got := Evaluate(base); got.Effect != Deny || got.PolicyID != "deny_unclassified" {
		t.Fatalf("enabled policy did not deny statement: %#v", got)
	}
}

func TestReadOnlyRejectsUnclassifiedStatements(t *testing.T) {
	input := Input{Statement: statement(t, "WAITFOR DELAY '00:00:01'"), ReadOnly: true, Disabled: map[string]bool{}, Enabled: map[string]bool{}}
	if got := Evaluate(input); got.Effect != Deny || got.PolicyID != "read_only_unclassified" {
		t.Fatalf("read-only unclassified statement was not denied: %#v", got)
	}
	input.Cleared = true
	if got := Evaluate(input); got.Effect != Allow {
		t.Fatalf("cleared unclassified statement was not allowed: %#v", got)
	}
}

func TestCassandraStatementsUseGuardrails(t *testing.T) {
	for _, query := range []string{"UPDATE users SET name='x'", "BEGIN BATCH INSERT INTO users (id) VALUES (1); UPDATE users SET name='x'; APPLY BATCH;"} {
		info, err := sqlguard.ParseCQL(query)
		if err != nil {
			t.Fatal(err)
		}
		decision := Evaluate(Input{Statement: info, Disabled: map[string]bool{}, Enabled: map[string]bool{}})
		if decision.Effect != Deny || decision.PolicyID != "deny_update_without_where" {
			t.Fatalf("%q: %+v", query, decision)
		}
	}
	info, err := sqlguard.ParseCQL("INSERT INTO users (id) VALUES (1)")
	if err != nil {
		t.Fatal(err)
	}
	decision := Evaluate(Input{Statement: info, ReadOnly: true, Disabled: map[string]bool{}, Enabled: map[string]bool{}})
	if decision.Effect != Deny || decision.PolicyID != "read_only_role" {
		t.Fatalf("read-only insert: %+v", decision)
	}
}

// A script is judged by one kind, and update, insert and delete rank the
// same, so the deciding kind used to hide the others: the delete of
// "UPDATE ... WHERE ...; DELETE FROM t" ran unguarded.
func TestScriptHidesNoUnscopedWrite(t *testing.T) {
	cases := []struct{ sql, policyID string }{
		{"update a set x=1 where id=1; delete from b", "deny_delete_without_where"},
		{"insert into a values (1); delete from b", "deny_delete_without_where"},
		{"delete from b where id=1; update a set x=1", "deny_update_without_where"},
		{"insert into a values (1); select * from b", "deny_select_without_where"},
	}
	for _, item := range cases {
		got := Evaluate(Input{Statement: statement(t, item.sql), Disabled: map[string]bool{}, Enabled: map[string]bool{}})
		if got.Effect != Deny || got.PolicyID != item.policyID {
			t.Fatalf("%q: want %s denial, got %#v", item.sql, item.policyID, got)
		}
	}
	scoped := Evaluate(Input{Statement: statement(t, "update a set x=1 where id=1; delete from b where id=2"), Disabled: map[string]bool{}, Enabled: map[string]bool{}})
	if scoped.Effect != Allow {
		t.Fatalf("fully scoped script denied: %#v", scoped)
	}
}

func TestAlterDropUsesDropGuardrail(t *testing.T) {
	for _, sql := range []string{"ALTER TABLE orders DROP COLUMN note", "ALTER TABLE orders DROP CONSTRAINT orders_fk", "ALTER TABLE orders ALTER COLUMN note DROP DEFAULT"} {
		got := Evaluate(Input{Statement: statement(t, sql)})
		if got.Effect != Deny || got.PolicyID != "deny_drop" {
			t.Fatal(sql, got)
		}
		allowed := Evaluate(Input{Statement: statement(t, sql), Disabled: map[string]bool{"deny_drop": true}})
		if allowed.Effect != Allow {
			t.Fatal("explicit policy setting was ignored", allowed)
		}
	}
	for _, sql := range []string{`ALTER TABLE orders ADD COLUMN "drop" TEXT`, `ALTER TABLE orders ADD COLUMN note TEXT DEFAULT 'drop'`, `ALTER TABLE orders /* DROP COLUMN x */ ADD COLUMN note TEXT`} {
		if got := Evaluate(Input{Statement: statement(t, sql)}); got.Effect != Allow {
			t.Fatal(sql, got)
		}
	}
}

func TestReadOnlyMayNotLiftItsReadOnlyMode(t *testing.T) {
	for _, sql := range []string{"SET default_transaction_read_only = off", "PRAGMA query_only = 0", "PRAGMA user_version = 3"} {
		got := Evaluate(Input{Statement: statement(t, sql), ReadOnly: true, Disabled: map[string]bool{}, Enabled: map[string]bool{}})
		if got.Effect != Deny || got.PolicyID != "read_only_role" {
			t.Fatalf("%q on a read-only connection: %#v", sql, got)
		}
		if got := Evaluate(Input{Statement: statement(t, sql), Disabled: map[string]bool{}, Enabled: map[string]bool{}}); got.Effect != Allow {
			t.Fatalf("%q on a writable connection: %#v", sql, got)
		}
	}
}
