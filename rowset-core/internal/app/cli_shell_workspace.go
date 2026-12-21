package app

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
)

const shellWorkspacePath = "/local/shell-workspace"

type shellWorkspaceSnapshot struct {
	Revision int64
	Document *domain.WorkspaceDocument
}

type shellWorkspaceSaver struct {
	session *cliSession
	mu      sync.Mutex
	remote  shellWorkspaceSnapshot
	local   domain.WorkspaceDocument
	base    domain.WorkspaceDocument
	forks   map[string]string
	last    int
}

type shellWorkspaceTick struct{}
type shellWorkspaceSaved struct{ err error }

func emptyShellDocument() domain.WorkspaceDocument {
	return domain.WorkspaceDocument{Version: 1, Tabs: []domain.WorkspaceTab{}}
}

func (s *cliSession) shellWorkspace(ctx context.Context) (shellWorkspaceSnapshot, error) {
	var snapshot shellWorkspaceSnapshot
	status, err := s.sessionRequestStatus(ctx, http.MethodGet, shellWorkspacePath, nil, &snapshot)
	if status == http.StatusNotFound {
		return snapshot, errors.New("the running Core does not support shell workspaces; run rowset restart and reopen rowsetsh")
	}
	if err != nil {
		return snapshot, err
	}
	if snapshot.Revision < 0 || (snapshot.Revision == 0) != (snapshot.Document == nil) ||
		(snapshot.Document != nil && !snapshot.Document.Valid(true)) {
		return snapshot, errors.New("Rowset returned an invalid shell workspace")
	}
	return snapshot, nil
}

func (s *shellWorkspace) restoreWorkspace(snapshot shellWorkspaceSnapshot) {
	document := emptyShellDocument()
	if snapshot.Document != nil {
		document = *snapshot.Document
	}
	for _, saved := range document.Tabs {
		connection := cliConnection{Name: saved.Title}
		if saved.ConnectionID != nil {
			connection.ID = *saved.ConnectionID
		}
		if found, ok := s.connectionByID(connection.ID); ok {
			connection = found
		}
		s.addTab(connection, saved.Database)
		tab := s.tabs[len(s.tabs)-1]
		tab.id, tab.database = saved.ID, saved.Database
		tab.editor.SetValue(saved.SQL)
	}
	for i, tab := range s.tabs {
		if tab.id == document.ActiveTabID {
			s.active = i
			break
		}
	}
	s.picking = len(s.tabs) == 0
	s.workspaceDirty = false
	s.workspaceSaver = &shellWorkspaceSaver{
		session: s.session, remote: snapshot, local: document, base: document, forks: make(map[string]string),
	}
}

func (s *shellWorkspace) connectionByID(connectionID string) (cliConnection, bool) {
	for _, connection := range s.connections {
		if connection.ID == connectionID {
			return connection, true
		}
	}
	return cliConnection{}, false
}

func (s *shellWorkspace) workspaceDocument() domain.WorkspaceDocument {
	document := emptyShellDocument()
	for _, tab := range s.tabs {
		item := domain.WorkspaceTab{ID: tab.id, Title: tab.connection.Name, SQL: tab.editor.Value(), Database: tab.database}
		if connectionID := tab.connection.ID; connectionID != "" {
			item.ConnectionID = &connectionID
		}
		document.Tabs = append(document.Tabs, item)
	}
	if len(s.tabs) > 0 {
		document.ActiveTabID = s.tabs[s.active].id
	}
	return document
}

func nextShellWorkspaceTick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return shellWorkspaceTick{} })
}

func (s *shellWorkspace) saveWorkspace() tea.Cmd {
	if s.workspaceSaver == nil || s.workspaceSaving || !s.workspaceDirty {
		return nil
	}
	s.workspaceSaving, s.workspaceDirty = true, false
	s.workspaceVersion++
	version, document := s.workspaceVersion, s.workspaceDocument()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, 8*time.Second)
		defer cancel()
		return shellWorkspaceSaved{s.workspaceSaver.save(ctx, version, document)}
	}
}

func (w *shellWorkspaceSaver) save(ctx context.Context, version int, document domain.WorkspaceDocument) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if version <= w.last {
		return nil
	}
	w.last = version
	if reflect.DeepEqual(document, w.local) {
		return nil
	}
	for range 4 {
		if err := ctx.Err(); err != nil {
			return err
		}
		remote := emptyShellDocument()
		if w.remote.Document != nil {
			remote = *w.remote.Document
		}
		local := document
		local.Tabs = slices.Clone(document.Tabs)
		for i, tab := range local.Tabs {
			if fork := w.forks[tab.ID]; fork != "" {
				local.Tabs[i].ID = fork
			}
		}
		if fork := w.forks[local.ActiveTabID]; fork != "" {
			local.ActiveTabID = fork
		}
		merged, forks := mergeShellWorkspace(w.base, &local, remote)
		if reflect.DeepEqual(merged, remote) {
			w.local, w.base = document, local
			return nil
		}
		input := struct {
			Revision int64                    `json:"revision"`
			Document domain.WorkspaceDocument `json:"document"`
		}{w.remote.Revision, merged}
		var result struct{ Revision int64 }
		status, err := w.session.sessionRequestStatus(ctx, http.MethodPut, shellWorkspacePath, input, &result)
		if status == http.StatusConflict {
			snapshot, err := w.session.shellWorkspace(ctx)
			if err != nil {
				return err
			}
			w.remote = snapshot
			continue
		}
		if err != nil {
			return err
		}
		if result.Revision != input.Revision+1 {
			return errors.New("Rowset returned an unexpected shell workspace revision")
		}
		for i, tab := range local.Tabs {
			if fork := forks[tab.ID]; fork != "" {
				w.forks[document.Tabs[i].ID] = fork
				local.Tabs[i].ID = fork
			}
		}
		if fork := forks[local.ActiveTabID]; fork != "" {
			local.ActiveTabID = fork
		}
		w.remote = shellWorkspaceSnapshot{result.Revision, &merged}
		w.local, w.base = document, local
		return nil
	}
	return errors.New("another shell kept changing the saved workspace; try saving again")
}

// A second shell can add tabs independently. When both edit the same tab,
// keep both drafts, with a stable new ID for the fork in this client.
func mergeShellWorkspace(base domain.WorkspaceDocument, local *domain.WorkspaceDocument, remote domain.WorkspaceDocument) (domain.WorkspaceDocument, map[string]string) {
	original := make(map[string]domain.WorkspaceTab, len(base.Tabs))
	edited := make(map[string]domain.WorkspaceTab, len(local.Tabs))
	for _, tab := range base.Tabs {
		original[tab.ID] = tab
	}
	for _, tab := range local.Tabs {
		edited[tab.ID] = tab
	}

	merged := emptyShellDocument()
	positions := make(map[string]int, len(remote.Tabs))
	for _, tab := range remote.Tabs {
		if before, existed := original[tab.ID]; existed && reflect.DeepEqual(tab, before) {
			if _, open := edited[tab.ID]; !open {
				continue
			}
		}
		positions[tab.ID] = len(merged.Tabs)
		merged.Tabs = append(merged.Tabs, tab)
	}
	forks := make(map[string]string)
	for _, tab := range local.Tabs {
		before := original[tab.ID]
		if reflect.DeepEqual(before, tab) {
			continue
		}
		if index, open := positions[tab.ID]; open {
			current := merged.Tabs[index]
			if reflect.DeepEqual(current, tab) || reflect.DeepEqual(current, before) {
				merged.Tabs[index] = tab
				continue
			}
			fork := id.New()
			forks[tab.ID] = fork
			tab.ID = fork
		}
		positions[tab.ID] = len(merged.Tabs)
		merged.Tabs = append(merged.Tabs, tab)
	}

	active := local.ActiveTabID
	if fork := forks[active]; fork != "" {
		active = fork
	}
	merged.ActiveTabID = remote.ActiveTabID
	if active != base.ActiveTabID {
		merged.ActiveTabID = active
	}
	if _, open := positions[merged.ActiveTabID]; !open {
		if _, localOpen := positions[active]; localOpen {
			merged.ActiveTabID = active
		} else if len(merged.Tabs) > 0 {
			merged.ActiveTabID = merged.Tabs[0].ID
		} else {
			merged.ActiveTabID = ""
		}
	}
	return merged, forks
}
