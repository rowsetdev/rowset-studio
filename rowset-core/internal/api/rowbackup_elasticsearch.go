package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// elasticsearchRowBackupPayload mirrors mongoBackupPayload's role for
// Elasticsearch: the document a WHERE-equivalent id matched right before an
// update or delete, kept whole so a restore is a full re-index rather than
// a field-by-field replay of the update.
type elasticsearchRowBackupPayload struct {
	BackupID  string          `json:"backupId"`
	UserID    string          `json:"userId"`
	Statement string          `json:"statement"`
	Database  string          `json:"database"`
	Index     string          `json:"index"`
	DocID     string          `json:"docId"`
	Source    json.RawMessage `json:"source,omitempty"`
}

// elasticsearchCaptureBackup fetches a document's current _source before an
// update or delete changes it. It returns nil (nothing to back up, not an
// error) when the document doesn't exist yet — an update/delete on a
// missing id fails on its own before this would ever be applied.
func (s *Server) elasticsearchCaptureBackup(ctx context.Context, identity domain.Identity, connection domain.Connection, target engine.Connection, database, index, docID, kind, statement string) Annotations {
	if s.vault == nil {
		return nil
	}
	source, exists, err := s.engines.ElasticsearchGet(ctx, target, index, docID)
	if err != nil {
		return Annotations{"backupSkipped": "the previous document could not be read: " + err.Error()}
	}
	if !exists {
		return nil
	}
	payload := elasticsearchRowBackupPayload{BackupID: id.New(), UserID: identity.UserID, Statement: statement, Database: database, Index: index, DocID: docID, Source: source}
	return s.storeRowBackup(identity, connection, payload, store.RowBackup{Database: database, Table: index, Kind: kind, Rows: 1})
}

func (p elasticsearchRowBackupPayload) envelope() (string, string) { return p.BackupID, p.UserID }

func (s *Server) openElasticsearchRowBackup(item store.RowBackup) (elasticsearchRowBackupPayload, error) {
	return openBackup[elasticsearchRowBackupPayload](s, item)
}

// elasticsearchRestoreScript is restoreSQL's counterpart: for review only,
// the same way mongoRestoreScript is (there's no free-text Elasticsearch
// query/write console to run this in either).
func elasticsearchRestoreScript(item store.RowBackup, payload elasticsearchRowBackupPayload) string {
	var out strings.Builder
	fmt.Fprintf(&out, "// Restores document %q of %q backed up before this %s:\n", payload.DocID, payload.Index, strings.ToUpper(item.Kind))
	for _, line := range strings.Split(strings.TrimSpace(payload.Statement), "\n") {
		out.WriteString("//   " + line + "\n")
	}
	out.WriteString("// For review only: re-indexes the document exactly as it was.\n// Use Activity → Row backups → Restore to actually apply it.\n\n")
	fmt.Fprintf(&out, "{\"index\":%q,\"id\":%q,\"document\":%s}\n", payload.Index, payload.DocID, payload.Source)
	return out.String()
}

// applyElasticsearchRowBackup is applyRowBackup for an Elasticsearch backup:
// same auth and policy checks, but the restore is a full re-index of the
// captured document instead of parsed SQL statements.
func (s *Server) applyElasticsearchRowBackup(w http.ResponseWriter, r *http.Request, connection domain.Connection, item store.RowBackup) {
	payload, err := s.openElasticsearchRowBackup(item)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the backup could not be read")
		return
	}
	label := fmt.Sprintf("document %s of %s", payload.DocID, payload.Index)
	s.restoreObjects(w, r, connection, sqlguard.Update, payload.Database, payload.Index, label, payload.Statement, func(ctx context.Context, target engine.Connection) (int64, error) {
		if _, err := s.engines.ElasticsearchIndex(ctx, target, engine.ElasticsearchIndexInput{Index: payload.Index, ID: payload.DocID, Document: payload.Source}); err != nil {
			return 0, err
		}
		return 1, nil
	})
}
