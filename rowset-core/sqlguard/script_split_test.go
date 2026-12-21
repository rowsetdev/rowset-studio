package sqlguard

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitScriptMatchesStudio(t *testing.T) {
	tests := []struct {
		dialect Dialect
		sql     string
		want    []string
	}{
		{DialectPostgres, "SELECT 1; SELECT 2;", []string{"SELECT 1", "SELECT 2"}},
		{DialectPostgres, "SELECT ';' AS a; -- c;\nSELECT 2", []string{"SELECT ';' AS a", "-- c;\nSELECT 2"}},
		{DialectMySQL, "CREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END; CALL p()", []string{"CREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END", "CALL p()"}},
		{DialectMSSQL, "SELECT 1; SELECT 2\nGO\nSELECT 3\n  go 2 -- twice\nSELECT go FROM t\nGO", []string{"SELECT 1; SELECT 2", "SELECT 3", "SELECT go FROM t"}},
		{DialectMSSQL, "SELECT 'a\nGO\nb'\n/*\nGO\n*/\nGO", []string{"SELECT 'a\nGO\nb'\n/*\nGO\n*/"}},
		{DialectMSSQL, "GO\n;\nGO", nil},
	}
	for _, test := range tests {
		got, err := SplitScript(test.dialect, test.sql)
		if err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("SplitScript(%s, %q) = %q, %v; want %q", test.dialect, test.sql, got, err, test.want)
		}
	}
}

func TestSplitCQLScriptKeepsBatchesWhole(t *testing.T) {
	got, err := SplitCQLScript("INSERT INTO t (id) VALUES (1);\nBEGIN UNLOGGED BATCH\n  INSERT INTO t (id) VALUES (2);\n  INSERT INTO t (id) VALUES (3);\nAPPLY BATCH;\nSELECT * FROM t WHERE name = 'a;b'")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !strings.HasPrefix(got[1], "BEGIN UNLOGGED BATCH") || !strings.HasSuffix(got[1], "APPLY BATCH;") || strings.Count(got[1], "INSERT") != 2 || !strings.Contains(got[2], "'a;b'") {
		t.Fatalf("statements = %q", got)
	}
}
