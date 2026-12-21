package domain

type WorkspaceTab struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	SQL          string  `json:"sql"`
	ConnectionID *string `json:"connectionId,omitempty"`
	Database     string  `json:"database,omitempty"`
	NodeRole     string  `json:"nodeRole,omitempty"`
	RestoreOf    string  `json:"restoreOf,omitempty"`
}

type WorkspaceDocument struct {
	Version     int            `json:"version"`
	Tabs        []WorkspaceTab `json:"tabs"`
	ActiveTabID string         `json:"activeTabId"`
}

func (doc WorkspaceDocument) Valid(shell bool) bool {
	if doc.Version != 1 {
		return false
	}
	if len(doc.Tabs) == 0 {
		return shell && doc.Tabs != nil && doc.ActiveTabID == ""
	}
	if !shell && len(doc.Tabs) > 100 {
		return false
	}
	ids := make(map[string]bool, len(doc.Tabs))
	for _, tab := range doc.Tabs {
		if tab.ID == "" || len(tab.ID) > 128 || ids[tab.ID] || len(tab.RestoreOf) > 128 || (tab.ConnectionID != nil && len(*tab.ConnectionID) > 128) {
			return false
		}
		if !shell && (len(tab.Title) > 512 || len(tab.Database) > 512) {
			return false
		}
		if tab.NodeRole != "" && tab.NodeRole != "primary" && tab.NodeRole != "secondary" {
			return false
		}
		ids[tab.ID] = true
	}
	return ids[doc.ActiveTabID]
}
