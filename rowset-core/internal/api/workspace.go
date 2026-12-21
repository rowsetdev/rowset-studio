package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

// workspaceLimit caps the saved editor tabs. A personal workspace keeps
// long scripts, so it allows more than a shared server.
func (s *Server) workspaceLimit() int64 {
	if s.config.Shared {
		return 768 * 1024
	}
	return 16 << 20
}

type workspaceEnvelope struct {
	UserID   string                   `json:"userId"`
	OrgID    string                   `json:"orgId"`
	Surface  store.WorkspaceSurface   `json:"surface,omitempty"`
	Document domain.WorkspaceDocument `json:"document"`
}

func (s *Server) getWorkspace(w http.ResponseWriter, r *http.Request) {
	s.readWorkspace(w, r, store.StudioWorkspace)
}

func (s *Server) getShellWorkspace(w http.ResponseWriter, r *http.Request) {
	s.readWorkspace(w, r, store.ShellWorkspace)
}

func (s *Server) readWorkspace(w http.ResponseWriter, r *http.Request, surface store.WorkspaceSurface) {
	w.Header().Set("Cache-Control", "no-store")
	identity := identityFromContext(r.Context())
	item, err := s.store.Workspace(r.Context(), identity.UserID, surface)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, 200, map[string]any{"revision": 0, "document": nil})
		return
	}
	if err != nil || s.vault == nil || len(item.Nonce) != 12 {
		writeError(w, 500, "WORKSPACE_UNAVAILABLE", "Workspace unavailable; existing drafts have not been changed.")
		return
	}
	plain, err := s.vault.Decrypt(item.Ciphertext, item.Nonce)
	var envelope workspaceEnvelope
	if err != nil {
		// The saved drafts are still there; this server just cannot read
		// them. Say which key is missing instead of leaving someone with a
		// blank screen and no way back.
		writeError(w, 500, "WORKSPACE_KEY_MISMATCH", "Your saved drafts were encrypted with a different key (ROWSET_ENC_KEY) and cannot be read by this installation. They are unchanged: put the original key back, or set ROWSET_ENC_KEY_PREVIOUS to it, and they open again.")
		return
	}
	if json.Unmarshal(plain, &envelope) != nil || envelope.UserID != identity.UserID || envelope.OrgID != identity.OrgID || envelope.Surface != surface || !envelope.Document.Valid(surface == store.ShellWorkspace) {
		writeError(w, 500, "WORKSPACE_UNAVAILABLE", "Workspace could not be decrypted or validated; existing drafts have not been changed.")
		return
	}
	writeJSON(w, 200, map[string]any{"revision": item.Revision, "document": envelope.Document})
}

func (s *Server) putWorkspace(w http.ResponseWriter, r *http.Request) {
	s.writeWorkspace(w, r, store.StudioWorkspace)
}

func (s *Server) putShellWorkspace(w http.ResponseWriter, r *http.Request) {
	s.writeWorkspace(w, r, store.ShellWorkspace)
}

func (s *Server) writeWorkspace(w http.ResponseWriter, r *http.Request, surface store.WorkspaceSurface) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, s.workspaceLimit())
	var input struct {
		Revision *int64                   `json:"revision"`
		Document domain.WorkspaceDocument `json:"document"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Revision == nil || *input.Revision < 0 || *input.Revision >= 9007199254740991 || !input.Document.Valid(surface == store.ShellWorkspace) {
		message := "Workspace must have version 1, 1–100 uniquely identified tabs, a valid active tab and an expected revision."
		if surface == store.ShellWorkspace {
			message = "Shell workspace must have version 1, unique tab IDs, a valid active tab and an expected revision."
		}
		writeError(w, 400, "BAD_WORKSPACE", message)
		return
	}
	identity := identityFromContext(r.Context())
	plain, err := json.Marshal(workspaceEnvelope{UserID: identity.UserID, OrgID: identity.OrgID, Surface: surface, Document: input.Document})
	if err != nil || s.vault == nil {
		writeError(w, 500, "WORKSPACE_UNAVAILABLE", "Workspace encryption unavailable")
		return
	}
	ciphertext, nonce, err := s.vault.Encrypt(plain)
	if err != nil {
		writeError(w, 500, "WORKSPACE_UNAVAILABLE", "Workspace encryption failed")
		return
	}
	err = s.store.SaveWorkspace(r.Context(), identity.UserID, surface, *input.Revision, ciphertext, nonce)
	if errors.Is(err, store.ErrWorkspaceConflict) {
		writeError(w, 409, "WORKSPACE_CONFLICT", "Another window saved a newer workspace. Export your unsaved drafts before reopening; no changes were overwritten.")
		return
	}
	if err != nil {
		writeError(w, 500, "WORKSPACE_UNAVAILABLE", "Workspace save failed")
		return
	}
	writeJSON(w, 200, map[string]any{"revision": *input.Revision + 1})
}
