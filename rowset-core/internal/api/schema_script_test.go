package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSchemaScriptsAuthorizeAndDoNotOpenDatabase(t *testing.T) {
	s, identity := personalServer(t)
	for _, readonly := range []bool{false, true} {
		body, _ := json.Marshal(map[string]any{"name": map[bool]string{false: "script", true: "readonly-script"}[readonly], "engine": "postgres", "host": "127.0.0.1", "port": 1, "database": "unreachable", "tlsMode": "disable", "readOnly": readonly})
		created := httptest.NewRecorder()
		s.createConnection(created, personalRequest(identity, string(body)))
		var connection struct{ ID string }
		if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &connection) != nil {
			t.Fatal(created.Body.String())
		}
		r := personalRequest(identity, `{"operation":"add-column","schema":"sales","table":"orders","columns":[{"name":"note","type":"TEXT","nullable":true}]}`)
		r.SetPathValue("id", connection.ID)
		w := httptest.NewRecorder()
		s.connectionSchemaScript(w, r)
		if readonly {
			if w.Code != 403 {
				t.Fatal(w.Code, w.Body.String())
			}
		} else if w.Code != 200 || !strings.Contains(w.Body.String(), "ALTER TABLE") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	r := personalRequest(identity, `{}`)
	r.SetPathValue("id", "missing")
	w := httptest.NewRecorder()
	s.connectionSchemaScript(w, r)
	if w.Code != 404 {
		t.Fatal("unknown saved connection should be rejected", w.Code)
	}
}
