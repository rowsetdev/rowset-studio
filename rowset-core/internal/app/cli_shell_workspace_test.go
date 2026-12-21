package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
)

func testShellDocument(active string, tabs ...domain.WorkspaceTab) domain.WorkspaceDocument {
	return domain.WorkspaceDocument{Version: 1, Tabs: tabs, ActiveTabID: active}
}

func TestRestoreShellWorkspaceKeepsUnavailableDrafts(t *testing.T) {
	connectionID, missingID := "warehouse", "removed"
	document := testShellDocument("second",
		domain.WorkspaceTab{ID: "first", ConnectionID: &connectionID, Database: "reporting", Title: "Old title", SQL: "SELECT 1\n-- draft"},
		domain.WorkspaceTab{ID: "second", ConnectionID: &missingID, Database: "old_db", Title: "Removed connection", SQL: "SELECT 2"},
	)
	shell := newShellWorkspace(context.Background(), nil, []cliConnection{{ID: connectionID, Name: "Warehouse", Engine: "postgres", Database: "default"}}, "table", 100)
	shell.restoreWorkspace(shellWorkspaceSnapshot{Revision: 2, Document: &document})
	if shell.picking || shell.active != 1 || shell.tabs[0].connection.Name != "Warehouse" || shell.tabs[0].database != "reporting" ||
		shell.tabs[0].editor.Value() != "SELECT 1\n-- draft" || shell.tabs[1].editor.Value() != "SELECT 2" {
		t.Fatal("saved tabs, database, active tab or drafts were not restored")
	}
	if cmd := shell.startQuery(shell.tabs[1]); cmd != nil || !strings.Contains(shell.notice, "unavailable") {
		t.Fatal("a missing connection should keep its draft but refuse execution")
	}
}

func TestConcurrentShellSavesKeepBothDraftsAndReuseFork(t *testing.T) {
	original := testShellDocument("same", domain.WorkspaceTab{ID: "same", SQL: "old"})
	server := shellWorkspaceSnapshot{Revision: 1, Document: &original}
	session := &cliSession{base: "http://127.0.0.1", client: &http.Client{Transport: shellRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut {
			var incoming shellWorkspaceSnapshot
			if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
				return nil, err
			}
			if incoming.Revision != server.Revision {
				return shellTestResponse(http.StatusConflict, "{}"), nil
			}
			server = shellWorkspaceSnapshot{Revision: server.Revision + 1, Document: incoming.Document}
		}
		raw, err := json.Marshal(server)
		return shellTestResponse(http.StatusOK, string(raw)), err
	})}}
	writer := func() *shellWorkspaceSaver {
		return &shellWorkspaceSaver{session: session, remote: server, local: original, base: original, forks: make(map[string]string)}
	}
	first, second := writer(), writer()
	ctx := context.Background()
	edit := func(w *shellWorkspaceSaver, version int, query string) {
		t.Helper()
		if err := w.save(ctx, version, testShellDocument("same", domain.WorkspaceTab{ID: "same", SQL: query})); err != nil {
			t.Fatal(err)
		}
	}
	edit(first, 2, "old")
	edit(first, 1, "stale draft")
	if server.Revision != 1 {
		t.Fatal("a save queued before a newer no-op overwrote its draft")
	}
	edit(first, 3, "first draft")
	edit(second, 1, "second draft")
	if len(server.Document.Tabs) != 2 || server.Document.Tabs[0].SQL != "first draft" || server.Document.Tabs[1].SQL != "second draft" {
		t.Fatalf("concurrent edit lost a draft: %+v", server.Document)
	}
	fork := server.Document.Tabs[1].ID
	edit(second, 2, "updated second draft")
	if len(server.Document.Tabs) != 2 || server.Document.Tabs[1].ID != fork || server.Document.Tabs[1].SQL != "updated second draft" ||
		server.Document.ActiveTabID != fork {
		t.Fatalf("edit did not keep targeting the same fork: %+v", server.Document)
	}
}
