package api

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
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
	connection, ok := s.familyConnection(w, r, redisEngines)
	if !ok {
		return
	}
	identity := identityFromContext(r.Context())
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
	database := redisDatabase(cmp.Or(input.Database, connection.Database))
	objects := keys
	if len(objects) == 0 {
		objects = []string{"*"}
	}
	raw, _ := json.Marshal(input)
	limit := 10000
	var (
		target    engine.Connection
		annotated Annotations
	)
	if class == engine.RedisRead {
		policyLimit, timeout, allowed := s.nosqlGuard(w, r, connection, nosqlObjects(sqlguard.Select, database, objects, len(keys) > 0), string(raw))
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
	info := nosqlObjects(kind, database, objects, class != engine.RedisFlush)
	if strings.EqualFold(input.Args[0], "FLUSHALL") {
		info.Tables[0].Schema = "*"
	}
	if strings.EqualFold(input.Args[0], "COPY") {
		if destination, _ := engine.RedisCopyDatabase(input.Args); destination != "" {
			info.Tables[1].Schema = destination
		}
	}
	target, ctx, cancel, run := s.nosqlWriteGuard(w, r, connection, database, info, string(raw))
	if !run {
		return
	}
	defer cancel()
	if input.Backup {
		switch {
		case len(keys) == 1:
			annotated = s.redisCaptureBackup(ctx, identity, connection, target, database, keys[0], backupKind(kind), string(raw))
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
	if err == nil && strings.EqualFold(args[0], "SCAN") {
		if page, ok := result.([]any); ok && len(page) == 2 {
			if keys, ok := page[1].([]any); ok {
				entries := make([]engine.RedisEntry, 0, len(keys))
				for _, key := range keys {
					if name, ok := key.(string); ok {
						entries = append(entries, engine.RedisEntry{Key: name})
					}
				}
				var allowed []engine.RedisEntry
				allowed, err = s.redisAllowedEntries(r, connection, target.Database, entries)
				filtered := make([]any, 0, len(allowed))
				for _, entry := range allowed {
					filtered = append(filtered, entry.Key)
				}
				page[1] = filtered
			}
		}
	}
	if err != nil {
		s.discardRowBackup(identity, backup)
	}
	duration, ok := s.recordOutcome(w, r, connection, statement, started, 1, err)
	if !ok {
		return
	}
	writeJSON(w, 200, backup.addTo(map[string]any{"result": result, "truncated": truncated, "durationMs": duration}))
}

func redisDatabase(value string) string {
	if strings.TrimSpace(value) == "" {
		return "0"
	}
	if number, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
		return strconv.Itoa(number)
	}
	return value
}
