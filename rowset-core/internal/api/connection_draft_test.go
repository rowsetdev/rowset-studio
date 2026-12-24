package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectionDraftIsTestedWithoutBeingSaved(t *testing.T) {
	s, identity := personalServer(t)
	path := filepath.Join(t.TempDir(), "draft.sqlite")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	try := func(input map[string]any) *httptest.ResponseRecorder {
		body, _ := json.Marshal(input)
		w := httptest.NewRecorder()
		s.testConnectionDraft(w, personalRequest(identity, string(body)))
		return w
	}
	if w := try(map[string]any{"engine": "sqlite", "database": path}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("good file: %d %s", w.Code, w.Body.String())
	}
	if w := try(map[string]any{"engine": "postgres", "host": "127.0.0.1", "port": 1, "database": "x", "connectionUsername": "x", "tlsMode": "disable"}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":false`) {
		t.Fatalf("closed port: %d %s", w.Code, w.Body.String())
	}
	if w := try(map[string]any{"engine": "nothing"}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown engine: %d %s", w.Code, w.Body.String())
	}
	saved, err := s.store.ListConnections(t.Context(), identity.OrgID)
	if err != nil || len(saved) != 0 {
		t.Fatalf("the test stored %d connections, %v", len(saved), err)
	}
}
