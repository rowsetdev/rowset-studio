package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGridSettingsAreKeptPerUser(t *testing.T) {
	s, owner := personalServer(t)
	read := func(want string) {
		t.Helper()
		w := httptest.NewRecorder()
		s.gridSettings(w, personalRequest(owner, ""))
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
			t.Fatalf("read: %d %s", w.Code, w.Body.String())
		}
	}
	save := func(body string) int {
		w := httptest.NewRecorder()
		s.saveGridSettings(w, personalRequest(owner, body))
		return w.Code
	}
	read(`{"saved":false,"density":"default","digitGroups":false}`)
	if code := save(`{"density":"compact","digitGroups":true}`); code != 200 {
		t.Fatalf("save: %d", code)
	}
	read(`{"saved":true,"density":"compact","digitGroups":true}`)
	if code := save(`{"density":"roomy","digitGroups":false}`); code != 200 {
		t.Fatalf("second save: %d", code)
	}
	if code := save(`{"density":"huge","digitGroups":true}`); code != 400 {
		t.Fatalf("unknown density: %d", code)
	}
	read(`{"saved":true,"density":"roomy","digitGroups":false}`)

	owner.UserID = "someone-else"
	read(`{"saved":false,"density":"default","digitGroups":false}`)
}

func TestGridSettingsNeedASession(t *testing.T) {
	s, _ := personalServer(t)
	for _, method := range []string{"GET", "PUT"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(method, "/api/grid-settings", strings.NewReader(`{"density":"compact"}`)))
		if w.Code != 401 {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
}
