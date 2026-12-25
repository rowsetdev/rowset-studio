package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLiveRedisCommandRunsDataCommandsUnderTheGuardrails runs redis-cli
// style commands through /redis/command: multi-field HSET with a row backup
// that restores the hash, list and sorted-set commands, FLUSHDB refused as
// a delete without WHERE, and administration commands refused outright.
func TestLiveRedisCommandRunsDataCommandsUnderTheGuardrails(t *testing.T) {
	host := os.Getenv("ROWSET_TEST_REDIS_HOST")
	if host == "" {
		t.Skip("redis test server not configured")
	}
	port := 6379
	if v := os.Getenv("ROWSET_TEST_REDIS_PORT"); v != "" {
		var err error
		if port, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	s, identity := personalServer(t)
	body, _ := json.Marshal(map[string]any{"name": "redis-command", "engine": "redis", "host": host, "port": port, "database": "0", "tlsMode": "disable"})
	w := httptest.NewRecorder()
	s.createConnection(w, personalRequest(identity, string(body)))
	var connection struct{ ID string }
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &connection) != nil {
		t.Fatalf("connection: %d %s", w.Code, w.Body.String())
	}
	prefix := "rowset:command:" + strconv.FormatInt(time.Now().UnixNano(), 36) + ":"
	send := func(handler func(http.ResponseWriter, *http.Request), id, payload string) (int, map[string]any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := personalRequest(identity, payload)
		r.SetPathValue("id", id)
		handler(w, r)
		var response map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &response)
		return w.Code, response
	}
	command := func(backup bool, args ...string) map[string]any {
		t.Helper()
		encoded, _ := json.Marshal(map[string]any{"args": args, "backup": backup})
		code, response := send(s.redisCommand, connection.ID, string(encoded))
		if code != http.StatusOK {
			t.Fatalf("%v: %d %v", args, code, response)
		}
		return response
	}
	hash := prefix + "user"
	t.Cleanup(func() { command(false, "DEL", hash, prefix+"queue", prefix+"board") })

	if got := command(false, "HSET", hash, "name", "ada", "age", "36")["result"]; got != float64(2) {
		t.Fatalf("HSET added %v fields", got)
	}
	changed := command(true, "HSET", hash, "name", "grace")
	backup, _ := changed["backup"].(map[string]any)
	if backup == nil {
		t.Fatalf("HSET with backup: %v", changed)
	}
	if got := command(false, "HGET", hash, "name")["result"]; got != "grace" {
		t.Fatalf("HGET after HSET: %v", got)
	}
	if code, response := send(s.applyRowBackup, backup["id"].(string), ""); code != http.StatusOK {
		t.Fatalf("restore: %d %v", code, response)
	}
	if got := command(false, "HGET", hash, "name")["result"]; got != "ada" {
		t.Fatalf("HGET after restore: %v", got)
	}
	// The key editor's own write and delete keep the same backups.
	for _, step := range []struct {
		handler func(http.ResponseWriter, *http.Request)
		payload map[string]any
		after   any
	}{
		{s.redisWrite, map[string]any{"key": hash, "type": "hash", "field": "name", "value": "linus", "backup": true}, "linus"},
		{s.redisDelete, map[string]any{"key": hash, "backup": true}, nil},
	} {
		encoded, _ := json.Marshal(step.payload)
		code, response := send(step.handler, connection.ID, string(encoded))
		saved, _ := response["backup"].(map[string]any)
		if code != http.StatusOK || saved == nil {
			t.Fatalf("%s: %d %v", encoded, code, response)
		}
		if got := command(false, "HGET", hash, "name")["result"]; got != step.after {
			t.Fatalf("after %s: %v", encoded, got)
		}
		if code, response := send(s.applyRowBackup, saved["id"].(string), ""); code != http.StatusOK {
			t.Fatalf("restore after %s: %d %v", encoded, code, response)
		}
		if got := command(false, "HGET", hash, "name")["result"]; got != "ada" {
			t.Fatalf("after restoring %s: %v", encoded, got)
		}
	}
	command(false, "RPUSH", prefix+"queue", "a", "b", "c")
	if got, _ := command(false, "LRANGE", prefix+"queue", "0", "-1")["result"].([]any); len(got) != 3 || got[2] != "c" {
		t.Fatalf("LRANGE: %v", got)
	}
	command(false, "ZADD", prefix+"board", "2", "two", "1", "one")
	if got, _ := command(false, "ZRANGE", prefix+"board", "0", "-1")["result"].([]any); len(got) != 2 || got[0] != "one" {
		t.Fatalf("ZRANGE: %v", got)
	}

	for _, refused := range []struct{ args, want string }{
		{`["FLUSHDB"]`, "WHERE"},
		{`["CONFIG","GET","maxmemory"]`, "not one of the data commands"},
		{`["KEYS","*"]`, "SCAN"},
	} {
		code, response := send(s.redisCommand, connection.ID, `{"args":`+refused.args+`}`)
		encoded, _ := json.Marshal(response)
		if code == http.StatusOK || !strings.Contains(string(encoded), refused.want) {
			t.Errorf("%s: %d %s", refused.args, code, encoded)
		}
	}
	if got := command(false, "EXISTS", hash)["result"]; got != float64(1) {
		t.Fatal("a refused FLUSHDB removed keys")
	}
	// Read-only diagnostics, as Redis Insight shows them; the subcommands
	// that change server state stay refused.
	command(false, "HGET", hash, "name")
	if got, _ := command(false, "SLOWLOG", "LEN")["result"].(float64); got < 0 {
		t.Fatalf("SLOWLOG LEN: %v", got)
	}
	if _, ok := command(false, "SLOWLOG", "GET", "5")["result"].([]any); !ok {
		t.Fatal("SLOWLOG GET returned no list")
	}
	if got, _ := command(false, "MEMORY", "USAGE", hash)["result"].(float64); got <= 0 {
		t.Fatalf("MEMORY USAGE: %v", got)
	}
	if got := command(false, "MEMORY", "STATS")["result"]; got == nil {
		t.Fatal("MEMORY STATS returned nothing")
	}
	if got, _ := command(false, "CLIENT", "LIST")["result"].(string); !strings.Contains(got, "cmd=client") {
		t.Fatalf("CLIENT LIST: %q", got)
	}
	command(false, "LATENCY", "LATEST")
	for _, refused := range [][]string{{"SLOWLOG", "RESET"}, {"CLIENT", "KILL", "ID", "1"}, {"CONFIG", "GET", "requirepass"}} {
		encoded, _ := json.Marshal(map[string]any{"args": refused})
		if code, response := send(s.redisCommand, connection.ID, string(encoded)); code == http.StatusOK {
			t.Fatalf("%v ran: %v", refused, response)
		}
	}
}
