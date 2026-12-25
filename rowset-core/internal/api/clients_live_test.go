package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// The row limit is applied while reading: the statement runs
// as written, without LIMIT or TOP added, and the stream stops at the limit.
// Each query here would produce billions of rows, so reading on past the
// limit would not finish in time.
func TestLiveRunStopsAtTheRowLimitWithoutReadingTheRest(t *testing.T) {
	huge := map[string]string{
		"postgres":  "SELECT a.n FROM generate_series(1, 100000) a(n) CROSS JOIN generate_series(1, 100000) b(n) WHERE a.n > 0",
		"mysql":     "SELECT 1 AS n FROM information_schema.collations a CROSS JOIN information_schema.collations b CROSS JOIN information_schema.collations c WHERE a.id > 0",
		"mariadb":   "SELECT 1 AS n FROM information_schema.collations a CROSS JOIN information_schema.collations b CROSS JOIN information_schema.collations c WHERE a.id > 0",
		"sqlserver": "SELECT 1 AS n FROM sys.all_objects a CROSS JOIN sys.all_objects b CROSS JOIN sys.all_objects c WHERE a.object_id > -2147483647",
	}
	for _, engine := range importEngines {
		t.Run(engine.engine, func(t *testing.T) {
			password := os.Getenv(engine.passwordEnv)
			if password == "" {
				t.Skip(engine.passwordEnv + " is not configured")
			}
			s, identity := personalServer(t)
			body, _ := json.Marshal(map[string]any{"name": "client-" + engine.engine, "engine": engine.engine, "host": "127.0.0.1", "port": liveSQLPort(t, engine.engine, engine.port), "database": "rowset_e2e", "connectionUsername": engine.user, "password": password, "tlsMode": "disable"})
			w := httptest.NewRecorder()
			s.createConnection(w, personalRequest(identity, string(body)))
			var created struct{ ID string }
			if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &created) != nil {
				t.Fatalf("connection: %d %s", w.Code, w.Body.String())
			}

			started := time.Now()
			query, _ := json.Marshal(map[string]any{"sql": huge[engine.engine]})
			w = importCall(t, s, identity, s.runQuery, "POST", created.ID, "", string(query))
			var result struct {
				RowCount  int
				Truncated bool
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
				t.Fatalf("query: %d %.300s", w.Code, w.Body.String())
			}
			elapsed := time.Since(started)
			if result.RowCount != 10000 || !result.Truncated {
				t.Fatalf("rows=%d truncated=%v", result.RowCount, result.Truncated)
			}
			if elapsed > 10*time.Second {
				t.Fatalf("stopping at the limit took %s; the rest of the result was read", elapsed)
			}
			t.Logf("10,000 rows then stopped in %s", elapsed.Round(time.Millisecond))
		})
	}
}
