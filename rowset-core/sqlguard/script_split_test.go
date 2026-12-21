package sqlguard

import (
	"reflect"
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
