package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A row cap of 100,000 was refused as "between 1 and 86400", the bound of
// the timeout policy.
func TestPolicyValueBoundsFollowTheirUnit(t *testing.T) {
	s, identity := personalServer(t)
	toggle := func(key, value string) (int, string) {
		w := httptest.NewRecorder()
		r := personalRequest(identity, `{"enabled":true,"value":"`+value+`"}`)
		r.SetPathValue("key", key)
		s.togglePolicy(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := toggle("limit_rows", "100000"); code != http.StatusOK {
		t.Fatalf("a 100,000 row cap: %d %s", code, body)
	}
	if code, body := toggle("limit_rows", "100000001"); code != http.StatusBadRequest || !strings.Contains(body, "rows") {
		t.Fatalf("an oversized row cap: %d %s", code, body)
	}
	if code, body := toggle("query_timeout_seconds", "86401"); code != http.StatusBadRequest || !strings.Contains(body, "seconds") {
		t.Fatalf("a timeout over a day: %d %s", code, body)
	}
}
