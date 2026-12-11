package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A database is often reachable without a password - a server started for
// development, a cluster whose authentication is off - and refusing to save
// such a connection left no way to open it at all. What is missing from the
// form is also named one field at a time, instead of the whole set.
func TestConnectionWithoutAPasswordIsSaved(t *testing.T) {
	s, identity := personalServer(t)
	save := func(fields map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(fields)
		w := httptest.NewRecorder()
		s.createConnection(w, personalRequest(identity, string(body)))
		return w
	}

	for _, probe := range []struct {
		name   string
		fields map[string]any
	}{
		{"cockroachdb started insecure", map[string]any{"name": "crdb", "engine": "cockroachdb", "host": "127.0.0.1", "port": 26257, "connectionUsername": "root", "password": "", "tlsMode": "disable"}},
		{"cassandra with authentication off", map[string]any{"name": "cass", "engine": "cassandra", "host": "127.0.0.1", "port": 9042, "connectionUsername": "", "password": "", "tlsMode": "disable"}},
		{"elasticsearch with security off", map[string]any{"name": "es", "engine": "elasticsearch", "host": "127.0.0.1", "port": 9200, "connectionUsername": "", "password": "", "tlsMode": "disable"}},
		{"postgres trusting the local user", map[string]any{"name": "pg", "engine": "postgres", "host": "127.0.0.1", "port": 5432, "connectionUsername": "postgres", "password": "", "tlsMode": "disable"}},
	} {
		if w := save(probe.fields); w.Code != http.StatusCreated {
			t.Errorf("%s: %d %s", probe.name, w.Code, w.Body.String())
		}
	}

	for _, probe := range []struct {
		missing, want string
		fields        map[string]any
	}{
		{"name", "a name is required", map[string]any{"name": "", "engine": "postgres", "host": "h", "port": 5432, "connectionUsername": "u", "password": "p"}},
		{"engine", "an engine is required", map[string]any{"name": "n", "engine": "", "host": "h", "port": 5432, "connectionUsername": "u", "password": "p"}},
		{"host", "a host is required", map[string]any{"name": "n", "engine": "postgres", "host": "", "port": 5432, "connectionUsername": "u", "password": "p"}},
		{"port", "a port between 1 and 65535 is required", map[string]any{"name": "n", "engine": "postgres", "host": "h", "port": 0, "connectionUsername": "u", "password": "p"}},
	} {
		w := save(probe.fields)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), probe.want) {
			t.Errorf("missing %s: %d %s, want %q", probe.missing, w.Code, w.Body.String(), probe.want)
		}
	}
}
