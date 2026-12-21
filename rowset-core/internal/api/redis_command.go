package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	sqlguard "github.com/rowsetdev/rowset-studio/rowset-core/sqlguard"
)

// redisCommand runs one Redis data command - HSET with several fields,
// LPUSH, ZADD, TTL, XRANGE and the rest of what redis-cli users type -
// through the same guardrails as the key browser: reads are reads, a write
// names its key, DEL deletes named keys, and FLUSHDB is a delete without a
// WHERE, refused unless that rule is turned off. Administration commands
// are not run at all.
func (s *Server) redisCommand(w http.ResponseWriter, r *http.Request) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return
	}
	identity := identityFromContext(r.Context())
	if connection.Engine != "redis" && connection.Engine != "valkey" {
		writeError(w, 400, "UNSUPPORTED", "this connection is not a Redis or Valkey connection")
		return
	}
	var input struct {
		Database string   `json:"database"`
		Args     []string `json:"args"`
		Backup   bool     `json:"backup"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	class, keys, err := engine.ClassifyRedisCommand(input.Args)
	if err != nil {
		writeError(w, 400, "UNSUPPORTED_COMMAND", err.Error())
		return
	}
	database := input.Database
	if database == "" {
		database = connection.Database
	}
	object := strings.Join(keys, " ")
	if object == "" {
		object = "*"
	}
	raw, _ := json.Marshal(input)
	limit := 10000
	var (
		target    engine.Connection
		annotated Annotations
	)
	if class == engine.RedisRead {
		policyLimit, timeout, allowed := s.nosqlReadGuard(w, r, connection, nosqlStatement(sqlguard.Select, database, object, len(keys) > 0), string(raw))
		if !allowed {
			return
		}
		if policyLimit > 0 && policyLimit < limit {
			limit = policyLimit
		}
		target, err = s.engineConnection(r, connection, database)
		if err != nil {
			writeError(w, 502, "EXEC_ERROR", err.Error())
			return
		}
		ctx, cancel := withConnectionTimeout(r, connection, timeout, 10*time.Minute)
		defer cancel()
		s.finishRedisCommand(w, r, ctx, connection, target, input.Args, limit, nil, string(raw))
		return
	}
	kind := map[engine.RedisCommandClass]sqlguard.Kind{engine.RedisWrite: sqlguard.Update, engine.RedisDelete: sqlguard.Delete, engine.RedisFlush: sqlguard.Delete}[class]
	info := nosqlStatement(kind, database, object, class != engine.RedisFlush)
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	if input.Backup {
		switch {
		case len(keys) == 1:
			backupKind := "update"
			if class == engine.RedisDelete {
				backupKind = "delete"
			}
			annotated = s.redisCaptureBackup(ctx, identity, connection, target, database, keys[0], backupKind, string(raw))
		default:
			annotated = Annotations{"backupSkipped": "commands on several keys, or on every key, are not backed up"}
		}
	}
	s.finishRedisCommand(w, r, ctx, connection, target, input.Args, limit, annotated, string(raw))
}

func (s *Server) finishRedisCommand(w http.ResponseWriter, r *http.Request, ctx context.Context, connection domain.Connection, target engine.Connection, args []string, limit int, backup Annotations, statement string) {
	identity := identityFromContext(r.Context())
	started := time.Now()
	result, truncated, err := s.engines.RedisCommand(ctx, target, args, limit)
	duration := time.Since(started).Milliseconds()
	if err != nil {
		s.discardRowBackup(identity, backup)
		s.recordActivity(r, connection.ID, statement, "error", 0, duration, "", "", auditMeta{decision: "allow", errorMessage: err.Error()})
		writeError(w, 502, "EXEC_ERROR", err.Error())
		return
	}
	s.recordActivity(r, connection.ID, statement, "success", 1, duration, "", "", auditMeta{decision: "allow"})
	writeJSON(w, 200, backup.addTo(map[string]any{"result": result, "truncated": truncated, "durationMs": duration}))
}
