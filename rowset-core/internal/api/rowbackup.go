package api

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// rowBackupLimit is the most rows an UPDATE or DELETE may change and still be
// backed up first.
const rowBackupLimit = 10_000

// rowBackupBytes is the most data those rows may hold. Ten thousand rows of a
// table with text, JSON or binary columns can be hundreds of megabytes, and a
// backup holds the rows, their encoded form, the JSON of that and the
// ciphertext at once, so the memory cost is several times the data. Past this
// much the backup is refused and the statement is left to the person to run
// without one, the same way too many rows is refused.
const rowBackupBytes = 64 << 20

// backupValue keeps a value's kind so the restore script can write it back.
type backupValue struct {
	Kind  string `json:"t"`
	Value string `json:"v,omitempty"`
}

// isBinaryType reports whether a database type holds raw bytes, which are
// written back as hex even when they happen to be valid text.
func isBinaryType(databaseType string) bool {
	databaseType = strings.ToUpper(databaseType)
	for _, kind := range []string{"BINARY", "BYTEA", "BLOB", "IMAGE", "UNIQUEIDENTIFIER", "BIT", "GEOMETRY", "GEOGRAPHY", "HIERARCHYID"} {
		if strings.Contains(databaseType, kind) {
			return true
		}
	}
	return false
}

func encodeBackupValue(value any, databaseType string) backupValue {
	switch v := value.(type) {
	case nil:
		return backupValue{Kind: "null"}
	case bool:
		return backupValue{Kind: "bool", Value: strconv.FormatBool(v)}
	case int64:
		return backupValue{Kind: "num", Value: strconv.FormatInt(v, 10)}
	case int32:
		return backupValue{Kind: "num", Value: strconv.FormatInt(int64(v), 10)}
	case int:
		return backupValue{Kind: "num", Value: strconv.Itoa(v)}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return backupValue{Kind: "text", Value: specialFloatName(v)}
		}
		return backupValue{Kind: "num", Value: strconv.FormatFloat(v, 'g', -1, 64)}
	case float32:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return backupValue{Kind: "text", Value: specialFloatName(float64(v))}
		}
		return backupValue{Kind: "num", Value: strconv.FormatFloat(float64(v), 'g', -1, 32)}
	case time.Time:
		// Zone-aware types keep the offset; the others take the wall-clock
		// value, which every engine reads back into the same column type.
		if databaseType == "" {
			return backupValue{Kind: "time", Value: v.Format("2006-01-02 15:04:05.999999999")}
		}
		return backupValue{Kind: "time", Value: engine.FormatTime(v, databaseType)}
	case []byte:
		if !isBinaryType(databaseType) && utf8.Valid(v) {
			return backupValue{Kind: "text", Value: string(v)}
		}
		return backupValue{Kind: "bytes", Value: hex.EncodeToString(v)}
	case string:
		return backupValue{Kind: "text", Value: v}
	default:
		return backupValue{Kind: "text", Value: fmt.Sprint(v)}
	}
}

// specialFloatName is how PostgreSQL spells NaN and the infinities.
func specialFloatName(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	default:
		return "-Infinity"
	}
}

// rowBackupPayload is encrypted; the envelope binds it to its record.
type rowBackupPayload struct {
	BackupID  string          `json:"backupId"`
	UserID    string          `json:"userId"`
	Statement string          `json:"statement"`
	Columns   []string        `json:"columns"`
	Key       []string        `json:"key"`
	Rows      [][]backupValue `json:"rows"`
	// Generated columns are derived by the database and never written back.
	Generated []string `json:"generated,omitempty"`
	// Identity columns need OVERRIDING SYSTEM VALUE (PostgreSQL, when
	// IdentityAlways) or IDENTITY_INSERT (SQL Server) to take their old value.
	Identity       []string `json:"identity,omitempty"`
	IdentityAlways bool     `json:"identityAlways,omitempty"`
	// Types are the database types of Columns, as the driver names them.
	Types []string `json:"types,omitempty"`
}

// storeRowBackup encrypts a payload under its own id and keeps it. item says
// what was backed up; who, where and when are filled in here. A backup that
// cannot be stored is reported as skipped, never as taken.
func (s *Server) storeRowBackup(identity domain.Identity, connection domain.Connection, payload backupEnvelope, item store.RowBackup) Annotations {
	failed := Annotations{"backupSkipped": "the backup could not be stored"}
	plain, err := json.Marshal(payload)
	if err != nil {
		return failed
	}
	if item.Ciphertext, item.Nonce, err = s.vault.Encrypt(plain); err != nil {
		return failed
	}
	item.ID, item.UserID = payload.envelope()
	item.OrgID, item.ConnectionID = identity.OrgID, connection.ID
	item.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.store.CreateRowBackup(context.Background(), item); err != nil {
		return failed
	}
	return Annotations{"backup": map[string]any{"id": item.ID, "rows": item.Rows}}
}

// backupKind names a write the way row backups record it.
func backupKind(kind sqlguard.Kind) string {
	if kind == sqlguard.Delete {
		return "delete"
	}
	return "update"
}

// discardRowBackup removes the backup of a statement that failed, since it
// changed nothing.
func (s *Server) discardRowBackup(identity domain.Identity, annotations Annotations) {
	if backup, ok := annotations["backup"].(map[string]any); ok {
		if backupID, ok := backup["id"].(string); ok {
			_ = s.store.DeleteRowBackup(context.Background(), backupID, identity.UserID)
		}
	}
}

// backupEnvelope is what every backup payload carries whatever engine it
// came from: the record it belongs to and the person it belongs to. Decrypting
// one is the same work each time, so openBackup does it once for all of them.
type backupEnvelope interface {
	envelope() (backupID, userID string)
}

// openBackup decrypts a backup and checks it against its own record, so a
// payload cannot be read under another record's or another person's id.
func openBackup[T backupEnvelope](s *Server, item store.RowBackup) (T, error) {
	var payload T
	if s.vault == nil {
		return payload, errors.New("secret vault unavailable")
	}
	plain, err := s.vault.Decrypt(item.Ciphertext, item.Nonce)
	if err != nil {
		return payload, err
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		return payload, errors.New("the backup does not belong to this record")
	}
	if backupID, userID := payload.envelope(); backupID != item.ID || userID != item.UserID {
		return payload, errors.New("the backup does not belong to this record")
	}
	return payload, nil
}

func (p rowBackupPayload) envelope() (string, string) { return p.BackupID, p.UserID }

func (s *Server) openRowBackup(item store.RowBackup) (rowBackupPayload, error) {
	return openBackup[rowBackupPayload](s, item)
}

// reachableRowBackup reads a backup the caller may act on: their own, or,
// for an administrator, any backup in the organisation. An approved write is
// executed for its author, so without this the one person allowed to clear
// that write would be the one person unable to undo it.
func (s *Server) reachableRowBackup(ctx context.Context, identity domain.Identity, id string) (store.RowBackup, error) {
	if identity.IsAdmin() {
		return s.store.OrgRowBackup(ctx, id, identity.OrgID)
	}
	return s.store.RowBackup(ctx, id, identity.UserID)
}

func (s *Server) listRowBackups(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	// An administrator sees the whole organisation's backups, since they are
	// the one who can put any of them back; everyone else sees their own.
	// This lists what was saved, not the values: those stay encrypted until
	// a restore or the admin-only script.
	items, err := s.store.ListRowBackups(r.Context(), identity.UserID)
	if identity.IsAdmin() {
		items, err = s.store.ListOrgRowBackups(r.Context(), identity.OrgID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "row backups unavailable")
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		statement := ""
		if payload, err := s.openRowBackup(item); err == nil {
			statement = payload.Statement
		}
		out = append(out, map[string]any{"id": item.ID, "userId": item.UserID, "connectionId": item.ConnectionID, "database": item.Database, "schema": item.Schema, "table": item.Table, "kind": item.Kind, "rows": item.Rows, "statement": statement, "createdAt": item.CreatedAt, "restoredAt": item.RestoredAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": out})
}

func (s *Server) rowBackupRestore(w http.ResponseWriter, r *http.Request) {
	// The script holds values as stored, before any result hook; on a shared
	// server only administrators may read it. Everyone can still restore.
	if identity := identityFromContext(r.Context()); s.config.Shared && !identity.IsAdmin() {
		writeError(w, http.StatusForbidden, "POLICY_DENIED", "only administrators can open a backup's script; use Restore instead")
		return
	}
	item, err := s.reachableRowBackup(r.Context(), identityFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "row backup not found")
		return
	}
	connection, err := s.store.Connection(r.Context(), item.ConnectionID)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "the connection no longer exists")
		return
	}
	script, err := s.rowBackupScript(connection.Engine, item)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the backup could not be read")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sql": script, "connectionId": item.ConnectionID, "database": item.Database, "table": item.Table})
}

func (s *Server) deleteRowBackup(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteRowBackup(r.Context(), r.PathValue("id"), identityFromContext(r.Context()).UserID); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// backupReadKey carries, between the backup and the write in one request, a
// backup that read no rows. It is removed before the response.
const backupReadKey = "backupRead"
