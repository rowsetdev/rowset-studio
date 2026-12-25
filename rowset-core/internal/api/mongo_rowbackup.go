package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// sqlKindFor classifies a row-backup restore for the policy engine:
// restoring a delete makes a document reappear (an insert), restoring an
// update replaces one in place (an update).
func sqlKindFor(backupKind string) sqlguard.Kind {
	if backupKind == "delete" {
		return sqlguard.Insert
	}
	return sqlguard.Update
}

// mongoBackupPayload mirrors rowBackupPayload's role for MongoDB: the
// documents a filter matched right before an update/delete, restored by
// putting each one back (insert for a delete, full replace by _id for an
// update — a partial $set update cannot be inverted field by field, so the
// whole pre-update document is kept instead).
type mongoBackupPayload struct {
	BackupID   string            `json:"backupId"`
	UserID     string            `json:"userId"`
	Statement  string            `json:"statement"`
	Collection string            `json:"collection"`
	Documents  []json.RawMessage `json:"documents"`
}

// mongoCaptureBackup reads the documents a change is about to touch with
// find and stores them as a row backup. find runs on the connection, or
// through a manual transaction's own session, so it sees exactly the state
// the write that follows is about to change.
//
// updateOne, deleteOne and replaceOne change one document, so their backup
// reads one; updateMany and deleteMany read every document they change.
// Reading all of them instead made a write that changes a single document
// fail outright once its filter matched more than the backup limit.
func (s *Server) mongoCaptureBackup(identity domain.Identity, connection domain.Connection, database string, change mongoChange, find func(engine.MongoFindInput) ([]json.RawMessage, bool, error)) Annotations {
	if s.vault == nil {
		return nil
	}
	kind := backupKind(change.kind)
	docs, more, err := find(engine.MongoFindInput{Collection: change.collection, Filter: change.filter, Limit: mongoBackupLimit(change.many)})
	if more && change.many {
		return Annotations{"backupBlocked": fmt.Sprintf("This %s changes more than %d documents, too many to back up. Narrow the filter, or turn off row backups for this write.", kind+"Many", rowBackupLimit)}
	}
	if err != nil {
		return Annotations{"backupSkipped": "the changed documents could not be read: " + err.Error()}
	}
	if len(docs) == 0 {
		return nil
	}
	payload := mongoBackupPayload{BackupID: id.New(), UserID: identity.UserID, Statement: change.statement, Collection: change.collection, Documents: docs}
	return s.storeRowBackup(identity, connection, payload, store.RowBackup{Database: database, Table: change.collection, Kind: kind, Rows: int64(len(docs))})
}

// mongoBackupLimit is how many documents a write's backup reads: the one an
// updateOne or deleteOne changes, or every one an updateMany or deleteMany
// changes, up to the row backup limit.
func mongoBackupLimit(many bool) int {
	if many {
		return rowBackupLimit
	}
	return 1
}

func (p mongoBackupPayload) envelope() (string, string) { return p.BackupID, p.UserID }

func (s *Server) openMongoRowBackup(item store.RowBackup) (mongoBackupPayload, error) {
	return openBackup[mongoBackupPayload](s, item)
}

// mongoDocumentID extracts a document's _id as Extended JSON, for the
// {"_id": ...} filter a restore uses to put it back in place.
func mongoDocumentID(doc json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(doc, &fields); err != nil {
		return nil, err
	}
	id, ok := fields["_id"]
	if !ok {
		return nil, errors.New("document has no _id")
	}
	raw, err := json.Marshal(map[string]json.RawMessage{"_id": id})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// mongoRestoreScript is restoreSQL's counterpart: shell-syntax text for
// review, opened in the editor rather than applied directly.
func mongoRestoreScript(item store.RowBackup, payload mongoBackupPayload) string {
	var out strings.Builder
	fmt.Fprintf(&out, "// Restores %d document(s) of %s backed up before this %s:\n", item.Rows, payload.Collection, strings.ToUpper(item.Kind))
	for _, line := range strings.Split(strings.TrimSpace(payload.Statement), "\n") {
		out.WriteString("//   " + line + "\n")
	}
	out.WriteString("// For review only: the Studio query bar understands find()/aggregate(),\n// not these calls. Use Activity → Row backups → Restore to actually apply them.\n\n")
	for _, doc := range payload.Documents {
		if item.Kind == "delete" {
			fmt.Fprintf(&out, "db.%s.insertOne(%s);\n", payload.Collection, doc)
		} else {
			id, err := mongoDocumentID(doc)
			if err != nil {
				fmt.Fprintf(&out, "// skipped a document with no _id\n")
				continue
			}
			fmt.Fprintf(&out, "db.%s.replaceOne(%s, %s);\n", payload.Collection, id, doc)
		}
	}
	return out.String()
}

// applyMongoRowBackup is applyRowBackup for a MongoDB backup: same auth and
// policy checks, but the restore runs through the Mongo write path instead
// of parsed SQL statements.
func (s *Server) applyMongoRowBackup(w http.ResponseWriter, r *http.Request, connection domain.Connection, item store.RowBackup) {
	payload, err := s.openMongoRowBackup(item)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the backup could not be read")
		return
	}
	if len(payload.Documents) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"rows": 0})
		return
	}
	label := fmt.Sprintf("%d document(s) of %s", item.Rows, payload.Collection)
	s.restoreObjects(w, r, connection, sqlKindFor(item.Kind), item.Database, payload.Collection, label, payload.Statement, func(ctx context.Context, target engine.Connection) (int64, error) {
		return s.mongoApplyRestore(ctx, target, item, payload)
	})
}

// mongoApplyRestore puts the backed-up documents back, one write at a time.
// Unlike the SQL restore this is not wrapped in a single transaction:
// MongoDB transactions require a replica set, and a restore should still
// work against a standalone server. A failure partway through is reported
// with how many documents it did manage before stopping.
func (s *Server) mongoApplyRestore(ctx context.Context, connection engine.Connection, item store.RowBackup, payload mongoBackupPayload) (int64, error) {
	var restored int64
	for _, doc := range payload.Documents {
		var err error
		if item.Kind == "delete" {
			_, err = s.engines.MongoInsertOne(ctx, connection, engine.MongoInsertInput{Collection: payload.Collection, Document: doc})
		} else {
			var docID json.RawMessage
			docID, err = mongoDocumentID(doc)
			if err == nil {
				err = s.engines.MongoReplaceOne(ctx, connection, engine.MongoReplaceInput{Collection: payload.Collection, Filter: docID, Document: doc})
			}
		}
		if err != nil {
			return restored, fmt.Errorf("after restoring %d of %d document(s): %w", restored, len(payload.Documents), err)
		}
		restored++
	}
	return restored, nil
}
