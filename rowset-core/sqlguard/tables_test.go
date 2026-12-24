package sqlguard

import (
	"slices"
	"testing"
)

// A "block table" rule sees only the tables listed here, so a table a
// statement reads and this list lacks is a way past the rule.
func TestEveryTableOfAStatementIsListed(t *testing.T) {
	for query, want := range map[string][]string{
		"SELECT * FROM a, secret":                                                {"a", "secret"},
		"SELECT * FROM a AS x, app.secret s WHERE x.id = s.id":                   {"a", "secret"},
		"SELECT * FROM a JOIN b ON a.id = b.id, secret":                          {"a", "b", "secret"},
		"SELECT * FROM (secret)":                                                 {"secret"},
		"SELECT * FROM ((a CROSS JOIN secret))":                                  {"a", "secret"},
		"SELECT * FROM (a, secret)":                                              {"a", "secret"},
		"SELECT * FROM ONLY secret":                                              {"secret"},
		"SELECT * FROM ONLY (secret)":                                            {"secret"},
		"SELECT * FROM only":                                                     {"only"},
		"SELECT * FROM (SELECT 1 FROM b, c) d, secret":                           {"b", "c", "secret"},
		"SELECT * FROM generate_series(1, 2) g, secret":                          {"generate_series", "secret"},
		"SELECT * FROM a, LATERAL (SELECT * FROM secret) z":                      {"a", "secret"},
		"SELECT * FROM a STRAIGHT_JOIN secret":                                   {"a", "secret"},
		"SELECT 1 UNION TABLE secret":                                            {"secret"},
		"UPDATE a, secret SET a.x = 1, a.y = 2":                                  {"a", "secret"},
		"UPDATE ONLY secret SET x = 1":                                           {"secret"},
		"UPDATE TOP (5) secret SET x = 1":                                        {"secret"},
		"DELETE FROM a USING b, secret WHERE a.id = b.id":                        {"a", "b", "secret"},
		"MERGE INTO a USING secret ON a.id = secret.id WHEN MATCHED THEN DELETE": {"a", "secret"},
		"INSERT secret VALUES (1)":                                               {"secret"},
		"DELETE secret WHERE id = 1":                                             {"secret"},
		"FROM a, secret":                                                         {"a", "secret"},
		"FROM t SELECT replace(name, 'a', 'b') WHERE id = 1":                     {"t"},
		"SUMMARIZE secret":                                                       {"secret"},
		"SUMMARIZE SELECT * FROM secret":                                         {"secret"},
		"SELECT * FROM (SUMMARIZE secret)":                                       {"secret"},
		"PIVOT secret ON y USING sum(amount)":                                    {"secret"},
		// Words and commas that name no table.
		"SELECT x FROM a ORDER BY x, y":                                                {"a"},
		"SELECT * FROM a JOIN b USING (id, name)":                                      {"a", "b"},
		"SELECT a IS DISTINCT FROM b, c FROM t":                                        {"t"},
		"SELECT EXTRACT(YEAR FROM d), z FROM t":                                        {"t"},
		"UPDATE a SET x = 1, y = 2 WHERE id = 1":                                       {"a"},
		"INSERT INTO a (x, y) SELECT 1, 2 FROM b ON DUPLICATE KEY UPDATE x = 1, y = 2": {"a", "b"},
		"INSERT INTO a VALUES (1), (2)":                                                {"a"},
		"DELETE FROM a USING TIMESTAMP 100 WHERE id = 5":                               {"a"},
		"SELECT pivot, summarize FROM t":                                               {"t"},
	} {
		info, err := Parse(query)
		if err != nil {
			t.Errorf("%s: %v", query, err)
			continue
		}
		got := []string{}
		for _, table := range info.Tables {
			got = append(got, table.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: tables %v, want %v", query, got, want)
		}
	}
}

func TestDuckDBReadsWithoutSelect(t *testing.T) {
	for query, want := range map[string]Kind{
		"FROM t LIMIT 1":                        Select,
		"FROM t SELECT * REPLACE (a AS b)":      Select,
		"SUMMARIZE t":                           Select,
		"SUMMARIZE SELECT * FROM t WHERE a=1":   Select,
		"PIVOT t ON y USING sum(a)":             Select,
		"UNPIVOT t ON a, b INTO NAME n VALUE v": Select,
		"FROM t DELETE FROM x":                  Delete,
		"SUMMARIZE DELETE FROM t":               Delete,
		"FROM t DROP TABLE x":                   DDL,
	} {
		if info, err := Parse(query); err != nil || info.Kind != want {
			t.Errorf("%s: %s (%v), want %s", query, info.Kind, err, want)
		}
	}
	// The rule against a SELECT without WHERE applies to the short form too.
	if info, _ := Parse("FROM t LIMIT 1"); !info.LacksWhere(Select) {
		t.Error("FROM t passes as scoped")
	}
	// No other engine opens a statement with these words.
	for _, dialect := range []Dialect{DialectPostgres, DialectMySQL, DialectMSSQL} {
		if info, _ := ParseDialect(dialect, "FROM t"); info.Kind != Other {
			t.Errorf("%s: FROM t is %s", dialect, info.Kind)
		}
	}
}
