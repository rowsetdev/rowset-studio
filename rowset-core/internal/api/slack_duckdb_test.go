//go:build cgo

package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/duckdb/duckdb-go/v2"
)

type slackRecorder struct {
	mu       sync.Mutex
	messages []string
	status   int
}

func (c *slackRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(r.Body)
	var body struct{ Text string }
	_ = json.Unmarshal(raw, &body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = append(c.messages, r.URL.String()+" "+body.Text)
	return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
}

func (c *slackRecorder) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	taken := c.messages
	c.messages = nil
	return taken
}

// Real statements and scheduled runs, with only the HTTP transport replaced.
func TestSlackIsToldAboutRunsAndLongStatements(t *testing.T) {
	recorder := &slackRecorder{status: http.StatusOK}
	previous := slackTransport
	slackTransport = recorder
	t.Cleanup(func() { slackTransport = previous })
	s, identity := personalServer(t)
	path := filepath.Join(t.TempDir(), "slack.duckdb")
	db, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	db.Close()
	body, _ := json.Marshal(map[string]any{"name": "local", "engine": "duckdb", "database": path})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	settings := func(runs string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"webhookUrl": "https://hooks.slack.com/services/T/B/x", "scheduleRuns": runs, "longQuerySeconds": 1})
		w := httptest.NewRecorder()
		s.saveSlackSettings(w, personalRequest(identity, string(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("settings: %d %s", w.Code, w.Body.String())
		}
	}
	expect := func(what string, wants ...string) {
		t.Helper()
		s.notifications.Wait()
		got := recorder.take()
		if len(wants) == 0 && len(got) == 0 {
			return
		}
		if len(got) != 1 || len(wants) == 0 {
			t.Errorf("%s: messages = %q", what, got)
			return
		}
		for _, want := range wants {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: %q misses %q", what, got[0], want)
			}
		}
	}
	run := func(sql string) {
		encoded, _ := json.Marshal(map[string]any{"sql": sql})
		importCall(t, s, identity, s.runQuery, "POST", connection.ID, "", string(encoded))
	}

	settings("all")
	w = httptest.NewRecorder()
	s.testSlack(w, personalRequest(identity, ""))
	if w.Code != http.StatusNoContent {
		t.Fatalf("test message: %d %s", w.Code, w.Body.String())
	}
	expect("test message", "https://hooks.slack.com/services/T/B/x Rowset is connected")

	run("SELECT 1")
	expect("fast statement")
	run("SELECT sleep_ms(1100), '<!channel>'")
	expect("slow SELECT", "*local* finished", "1 row(s)", "&lt;!channel&gt;")
	run("CREATE TABLE t AS SELECT sleep_ms(1100)")
	expect("slow write", "*local* finished")
	run("SELECT error('boom') FROM (SELECT sleep_ms(1100) AS a) WHERE a IS NULL")
	expect("slow failure", "failed", "boom")

	schedule := func(sql string) {
		t.Helper()
		w := scheduleRequest(t, s, identity, "POST", "", scheduleBody(connection.ID, sql, t.TempDir(), nil), s.createScheduled)
		var created struct{ ID string }
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &created) != nil {
			t.Fatalf("schedule: %d %s", w.Code, w.Body.String())
		}
		past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
		if err := s.store.SetScheduledNextRun(context.Background(), created.ID, &past); err != nil {
			t.Fatal(err)
		}
		s.startDueSchedules(context.Background(), time.Now())
		s.scheduleRuns.Wait()
	}
	schedule("SELECT 1 AS one")
	expect("scheduled run", "Daily sales", "wrote 1 row(s)", ".csv")
	schedule("SELECT sleep_ms(1100)")
	expect("slow scheduled run is one message", "wrote 1 row(s)")
	schedule("SELECT * FROM missing")
	expect("failed run", "Daily sales", "failed", "missing")
	settings("failures")
	schedule("SELECT 1 AS one")
	expect("failures only: success")
	schedule("SELECT * FROM missing")
	expect("failures only: failure", "failed")
	settings("off")
	schedule("SELECT * FROM missing")
	expect("off")
}
