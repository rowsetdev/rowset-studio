package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

func TestMyHistorySpansConnectionsButOnlyTheCaller(t *testing.T) {
	s, identity := personalServer(t)
	ctx := context.Background()
	for _, item := range []domain.QueryHistory{
		{ID: "mine-a", UserID: identity.UserID, ConnectionID: "connection-a", SQL: "SELECT 1", Status: "success", CreatedAt: store.NowString()},
		{ID: "mine-b", UserID: identity.UserID, ConnectionID: "connection-b", SQL: "SELECT 2", Status: "error", CreatedAt: store.NowString()},
		{ID: "theirs", UserID: "someone-else", ConnectionID: "connection-a", SQL: "SELECT secret", Status: "success", CreatedAt: store.NowString()},
	} {
		if err := s.activity.CreateQueryHistory(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest("GET", "/api/history", nil).WithContext(context.WithValue(ctx, contextKey{}, identity))
	w := httptest.NewRecorder()
	s.myHistory(w, r)
	var body struct {
		History []struct {
			ID, ConnectionID, SQL string
		} `json:"history"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("history: %d %s", w.Code, w.Body.String())
	}
	seen := map[string]string{}
	for _, item := range body.History {
		seen[item.ID] = item.ConnectionID
	}
	if len(seen) != 2 || seen["mine-a"] != "connection-a" || seen["mine-b"] != "connection-b" {
		t.Fatalf("want only the caller's two statements with connection ids, got %s", w.Body.String())
	}
}

func TestConnectionHistorySearchFiltersBeforeLimitAndScopesToCaller(t *testing.T) {
	s, identity := personalServer(t)
	ctx := context.Background()
	connectionResponse := httptest.NewRecorder()
	s.createConnection(connectionResponse, personalRequest(identity, `{"name":"History DB","engine":"postgres","host":"localhost","port":5432,"database":"postgres","connectionUsername":"rowset"}`))
	var connection struct{ ID string }
	if err := json.Unmarshal(connectionResponse.Body.Bytes(), &connection); err != nil || connectionResponse.Code != 201 || connection.ID == "" {
		t.Fatalf("save connection: %d %s", connectionResponse.Code, connectionResponse.Body.String())
	}
	for _, item := range []domain.QueryHistory{
		{ID: "older-match", UserID: identity.UserID, ConnectionID: connection.ID, SQL: "SELECT 'Case_%_Probe'", CreatedAt: "2026-01-01 00:00:00"},
		{ID: "other-connection", UserID: identity.UserID, ConnectionID: "elsewhere", SQL: "SELECT 'case_%_probe'", CreatedAt: store.NowString()},
		{ID: "other-caller", UserID: "someone-else", ConnectionID: connection.ID, SQL: "SELECT 'case_%_probe'", CreatedAt: store.NowString()},
		{ID: "wildcard-decoy", UserID: identity.UserID, ConnectionID: connection.ID, SQL: "SELECT 'caseAAprobe'", CreatedAt: store.NowString()},
	} {
		if err := s.activity.CreateQueryHistory(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 200 {
		item := domain.QueryHistory{ID: fmt.Sprintf("recent-%d", i), UserID: identity.UserID, ConnectionID: connection.ID, SQL: "SELECT 1", CreatedAt: store.NowString()}
		if err := s.activity.CreateQueryHistory(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	query := url.Values{"q": {"case_%_probe"}}
	r := httptest.NewRequest("GET", "/api/connections/"+connection.ID+"/history?"+query.Encode(), nil)
	r = r.WithContext(context.WithValue(r.Context(), contextKey{}, identity))
	r.SetPathValue("id", connection.ID)
	w := httptest.NewRecorder()
	s.queryHistory(w, r)
	var body struct{ History []domain.QueryHistory }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 200 || len(body.History) != 1 || body.History[0].ID != "older-match" {
		t.Fatalf("want only the older matching query, got %d %s (%v)", w.Code, w.Body.String(), err)
	}
}
