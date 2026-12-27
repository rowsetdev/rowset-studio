package engine

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/crypto/ssh"
)

// redisClient opens a client and returns the cleanup that closes it and its
// SSH tunnel, if any. Every caller must defer the cleanup.
// redisClient returns the connection's shared client (see sharedClients)
// and the release every caller must defer. Rowset runs no command that
// changes connection state (SELECT, MULTI, CLIENT, blocking reads), so one
// pooled client serves every request.
func redisClient(ctx context.Context, connection Connection) (*goredis.Client, func(), error) {
	return redisClients.checkout(poolKey(connection), func() (*goredis.Client, *ssh.Client, error) {
		return openRedisClient(ctx, connection)
	})
}

func openRedisClient(ctx context.Context, connection Connection) (*goredis.Client, *ssh.Client, error) {
	db := 0
	if strings.TrimSpace(connection.Database) != "" {
		parsed, err := strconv.Atoi(strings.TrimSpace(connection.Database))
		if err != nil || parsed < 0 || parsed > 15 {
			return nil, nil, errors.New("database must be a Redis DB index between 0 and 15")
		}
		db = parsed
	}
	tlsCfg, err := tlsConfig(connection.TLS, connection.Host)
	if err != nil {
		return nil, nil, err
	}
	opts := &goredis.Options{
		Addr:        net.JoinHostPort(connection.Host, fmt.Sprint(connection.Port)),
		Username:    connection.Username,
		Password:    connection.Password,
		DB:          db,
		DialTimeout: redisDialTimeout,
		// Two attempts, not go-redis's five: a server that never answers
		// costs 20s, not 50s, before the user sees why.
		DialerRetries:         2,
		ReadTimeout:           24 * time.Hour,
		ContextTimeoutEnabled: true,
	}
	var tunnel *ssh.Client
	dial := (&net.Dialer{Timeout: redisDialTimeout}).DialContext
	if connection.SSH.enabled() {
		tunnel, err = dialSSH(ctx, connection.SSH, nil)
		if err != nil {
			return nil, nil, err
		}
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return tunnelDial(ctx, tunnel, network, addr)
		}
	}
	opts.Dialer = redisDialer(dial, tlsCfg)
	return goredis.NewClient(opts), tunnel, nil
}

const redisDialTimeout = 10 * time.Second

// redisDialer dials and, with TLS, finishes the handshake within the dial
// timeout. go-redis would otherwise leave the handshake to the first command,
// which against a server without TLS waits for the query timeout and then
// fails with a bare "context deadline exceeded".
func redisDialer(dial func(context.Context, string, string) (net.Conn, error), config *tls.Config) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil || config == nil {
			return conn, err
		}
		handshakeCtx, cancel := context.WithTimeout(ctx, redisDialTimeout)
		defer cancel()
		secure := tls.Client(conn, config)
		if err := secure.HandshakeContext(handshakeCtx); err != nil {
			_ = conn.Close()
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(handshakeCtx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("TLS handshake with %s got no answer within %s; if the server runs without TLS, set the connection's TLS mode to disable", addr, redisDialTimeout)
			}
			return nil, fmt.Errorf("TLS handshake with %s: %w", addr, err)
		}
		return secure, nil
	}
}

func redisTest(ctx context.Context, connection Connection) error {
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	return client.Ping(ctx).Err()
}

// redisDatabases lists the numbered DBs (0-15) that INFO keyspace reports as
// non-empty, always including the connection's own selected DB.
func redisDatabases(ctx context.Context, connection Connection) ([]string, error) {
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	info, err := client.Info(ctx, "keyspace").Result()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var result []string
	for _, line := range strings.Split(info, "\r\n") {
		if !strings.HasPrefix(line, "db") {
			continue
		}
		name := line[:strings.Index(line, ":")]
		name = strings.TrimPrefix(name, "db")
		if !seen[name] {
			seen[name] = true
			result = append(result, name)
		}
	}
	self := strconv.Itoa(int(client.Options().DB))
	if !seen[self] {
		result = append([]string{self}, result...)
	}
	return result, nil
}

// redisSchema groups a sample of keys by their Redis type (string, hash,
// list, set, zset, stream) as pseudo-tables, since Redis itself has no
// schema. Scanning is capped so a very large keyspace stays responsive.
func redisSchema(ctx context.Context, connection Connection) (Schema, error) {
	result := Schema{Tables: map[string][]Column{}, Indexes: map[string][]Index{}, Views: map[string]bool{}}
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return result, err
	}
	defer cleanup()
	dbName := strconv.Itoa(int(client.Options().DB))
	types := map[string]int{}
	var cursor uint64
	scanned := 0
	for {
		keys, next, err := client.Scan(ctx, cursor, "*", 500).Result()
		if err != nil {
			return result, err
		}
		// One pipelined round trip per batch: TYPE per key one by one took
		// seconds on a remote server just to open the connection.
		pipe := client.Pipeline()
		kinds := make([]*goredis.StatusCmd, len(keys))
		for i, key := range keys {
			kinds[i] = pipe.Type(ctx, key)
		}
		if _, err := pipe.Exec(ctx); err != nil && !redisReplyError(err) {
			return result, err
		}
		for _, kind := range kinds {
			if name, err := kind.Result(); err == nil && name != "none" {
				types[name]++
			}
		}
		scanned += len(keys)
		cursor = next
		if cursor == 0 || scanned >= 5000 {
			break
		}
	}
	if cursor != 0 {
		result.Warnings = append(result.Warnings, "Key types are sampled from the first 5000 keys scanned; the full keyspace may contain other types.")
	}
	for kind, count := range types {
		key := tableKey(dbName, kind)
		result.Tables[key] = []Column{{Schema: dbName, Table: kind, Name: "key", DataType: "string"}, {Schema: dbName, Table: kind, Name: "value", DataType: kind}, {Schema: dbName, Table: kind, Name: "ttl", DataType: "seconds"}}
		_ = count
	}
	return result, nil
}

type RedisScanInput struct {
	Database string `json:"database"`
	Pattern  string `json:"pattern"`
	Type     string `json:"type"`
	Cursor   uint64 `json:"cursor"`
	Offset   int    `json:"offset,omitempty"`
	Count    int    `json:"count,omitempty"`
	Limit    int    `json:"limit"`
}

type RedisEntry struct {
	Key   string          `json:"key"`
	Type  string          `json:"type"`
	TTL   int64           `json:"ttl"`
	Value json.RawMessage `json:"value"`
}

// Resume a partial batch at the original cursor with the same COUNT.
// Offset counts raw keys, before filtering by type or policy. Like SCAN,
// this is a live view and cannot guarantee a snapshot during mutations.
type RedisScanPage struct {
	Entries       []RedisEntry
	Cursor        uint64
	Offset, Count int
	Truncated     bool
}

// RedisScan lists keys matching a glob pattern (SCAN, never KEYS, so a large
// keyspace never blocks the server) and previews each value, truncated so a
// huge collection or string cannot flood the response. Each SCAN batch costs
// two pipelined round trips (TYPE and TTL, then the previews) instead of
// three or more per key.
func (m *Manager) RedisScan(ctx context.Context, connection Connection, input RedisScanInput) (RedisScanPage, error) {
	if input.Limit <= 0 {
		input.Limit = 100
	}
	if input.Limit > 1000 {
		return RedisScanPage{}, errors.New("limit must be 1000 or less")
	}
	pattern := input.Pattern
	if strings.TrimSpace(pattern) == "" {
		pattern = "*"
	}
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return RedisScanPage{}, err
	}
	defer cleanup()
	if input.Offset < 0 || input.Count < 0 || input.Count > 1000 {
		return RedisScanPage{}, errors.New("invalid scan position")
	}
	page := RedisScanPage{Cursor: input.Cursor, Offset: input.Offset, Count: input.Count}
	// Bound the work even when the pattern or type rarely matches.
	for range 100 {
		if page.Count == 0 {
			page.Count = max(input.Limit-len(page.Entries), 100)
		}
		keys, next, err := client.Scan(ctx, page.Cursor, pattern, int64(page.Count)).Result()
		if err != nil {
			return RedisScanPage{}, err
		}
		offset := min(page.Offset, len(keys))
		entries, consumed, err := redisDescribe(ctx, client, keys[offset:], input.Type, input.Limit-len(page.Entries))
		if err != nil {
			return RedisScanPage{}, err
		}
		page.Entries = append(page.Entries, entries...)
		if offset+consumed < len(keys) {
			page.Offset = offset + consumed
			page.Truncated = true
			return page, nil
		}
		page.Cursor, page.Offset, page.Count = next, 0, 0
		if next == 0 {
			return page, nil
		}
		if len(page.Entries) == input.Limit {
			break
		}
	}
	page.Truncated = true
	return page, nil
}

// redisDescribe reads the type, TTL and a value preview of keys in two
// pipelines. Keys deleted between SCAN and TYPE, and keys of another type
// than wanted, are left out.
func redisDescribe(ctx context.Context, client *goredis.Client, keys []string, wantType string, room int) ([]RedisEntry, int, error) {
	if len(keys) == 0 {
		return nil, 0, nil
	}
	pipe := client.Pipeline()
	types := make([]*goredis.StatusCmd, len(keys))
	ttls := make([]*goredis.DurationCmd, len(keys))
	for i, key := range keys {
		types[i] = pipe.Type(ctx, key)
		ttls[i] = pipe.TTL(ctx, key)
	}
	if _, err := pipe.Exec(ctx); err != nil && !redisReplyError(err) {
		return nil, 0, err
	}
	consumed := len(keys)
	entries := make([]RedisEntry, 0, min(room, len(keys)))
	previews := client.Pipeline()
	var reads []func() (json.RawMessage, error)
	for i, key := range keys {
		kind, err := types[i].Result()
		if err != nil || kind == "none" || wantType != "" && kind != wantType {
			continue
		}
		if len(entries) == room {
			consumed = i
			break
		}
		entries = append(entries, RedisEntry{Key: key, Type: kind, TTL: redisTTLSeconds(ttls[i].Val())})
		reads = append(reads, queueRedisPreview(ctx, previews, key, kind))
	}
	if len(reads) == 0 {
		return entries, consumed, nil
	}
	if _, err := previews.Exec(ctx); err != nil && !redisReplyError(err) {
		return nil, 0, err
	}
	for i, read := range reads {
		value, err := read()
		if err != nil {
			value = json.RawMessage(fmt.Sprintf("%q", "error: "+err.Error()))
		}
		entries[i].Value = value
	}
	return entries, consumed, nil
}

// redisReplyError reports an error the server answered for one command (a
// key that changed type between commands); the pipeline's other replies are
// still good. Network and context errors are not reply errors.
func redisReplyError(err error) bool {
	var reply goredis.Error
	return errors.Is(err, goredis.Nil) || errors.As(err, &reply) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// redisTTLSeconds keeps Redis's own TTL convention: -1 for a key without an
// expiry, -2 for a key that is gone. go-redis reports those as -1 ns and
// -2 ns, which whole seconds would round to 0, "expires now".
func redisTTLSeconds(ttl time.Duration) int64 {
	if ttl < 0 {
		return int64(ttl)
	}
	return int64(ttl / time.Second)
}

type RedisWriteInput struct {
	Database   string `json:"database"`
	Key        string `json:"key"`
	Type       string `json:"type"`  // "string" or "hash"
	Field      string `json:"field"` // required when type is "hash"
	Value      string `json:"value"`
	TTLSeconds int    `json:"ttlSeconds"` // 0 leaves any existing TTL untouched for hash; string SET clears it unless positive
}

// RedisWrite sets a string value or one hash field. Only these two types are
// supported for now; list/set/zset/stream editing is not exposed yet.
func (m *Manager) RedisWrite(ctx context.Context, connection Connection, input RedisWriteInput) error {
	if strings.TrimSpace(input.Key) == "" {
		return errors.New("key is required")
	}
	if input.TTLSeconds < 0 {
		return errors.New("ttlSeconds must be zero or positive")
	}
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	switch input.Type {
	case "string":
		ttl := time.Duration(input.TTLSeconds) * time.Second
		return client.Set(ctx, input.Key, input.Value, ttl).Err()
	case "hash":
		if strings.TrimSpace(input.Field) == "" {
			return errors.New("field is required for hash writes")
		}
		if err := client.HSet(ctx, input.Key, input.Field, input.Value).Err(); err != nil {
			return err
		}
		if input.TTLSeconds > 0 {
			return client.Expire(ctx, input.Key, time.Duration(input.TTLSeconds)*time.Second).Err()
		}
		return nil
	default:
		return fmt.Errorf("writing a %q key is not supported yet; only string and hash are", input.Type)
	}
}

type RedisBulkWriteInput struct {
	Database string            `json:"database"`
	Writes   []RedisWriteInput `json:"writes"`
}

// RedisBulkWrite runs several string/hash writes in one pipeline (up to
// 10,000), the same "no bulk APIs" limit row backups and CSV import use.
// Every write is validated before any of them run, including that no hash
// write targets an existing key of another type, so a bad entry never leaves
// some keys written and others not. A write that still fails on the server
// does not stop the others; the error then says how many were written.
func (m *Manager) RedisBulkWrite(ctx context.Context, connection Connection, input RedisBulkWriteInput) (int, error) {
	if len(input.Writes) == 0 {
		return 0, errors.New("at least one write is required")
	}
	if len(input.Writes) > 10000 {
		return 0, errors.New("at most 10000 writes can run at once")
	}
	for i, write := range input.Writes {
		if strings.TrimSpace(write.Key) == "" {
			return 0, fmt.Errorf("write %d: key is required", i+1)
		}
		if write.TTLSeconds < 0 {
			return 0, fmt.Errorf("write %d: ttlSeconds must be zero or positive", i+1)
		}
		if write.Type == "hash" && strings.TrimSpace(write.Field) == "" {
			return 0, fmt.Errorf("write %d: field is required for hash writes", i+1)
		}
		if write.Type != "string" && write.Type != "hash" {
			return 0, fmt.Errorf("write %d: writing a %q key is not supported yet; only string and hash are", i+1, write.Type)
		}
	}
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	// SET replaces a key of any type, but HSET fails on a non-hash key.
	types := make([]*goredis.StatusCmd, len(input.Writes))
	if _, err := client.Pipelined(ctx, func(pipe goredis.Pipeliner) error {
		for i, write := range input.Writes {
			if write.Type == "hash" {
				types[i] = pipe.Type(ctx, write.Key)
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for i, command := range types {
		if command != nil && command.Val() != "none" && command.Val() != "hash" {
			return 0, fmt.Errorf("write %d: key %q holds a %s, not a hash; nothing was written", i+1, input.Writes[i].Key, command.Val())
		}
	}
	writes := make([][]goredis.Cmder, len(input.Writes))
	_, err = client.Pipelined(ctx, func(pipe goredis.Pipeliner) error {
		for i, write := range input.Writes {
			switch write.Type {
			case "string":
				writes[i] = append(writes[i], pipe.Set(ctx, write.Key, write.Value, time.Duration(write.TTLSeconds)*time.Second))
			case "hash":
				writes[i] = append(writes[i], pipe.HSet(ctx, write.Key, write.Field, write.Value))
				if write.TTLSeconds > 0 {
					writes[i] = append(writes[i], pipe.Expire(ctx, write.Key, time.Duration(write.TTLSeconds)*time.Second))
				}
			}
		}
		return nil
	})
	if err == nil {
		return len(input.Writes), nil
	}
	written, failed := 0, -1
	for i, commands := range writes {
		ok := len(commands) > 0
		for _, command := range commands {
			ok = ok && command.Err() == nil
		}
		if ok {
			written++
		} else if failed < 0 {
			failed = i
		}
	}
	if failed < 0 || written == 0 {
		return written, err
	}
	return written, fmt.Errorf("%d of %d writes were written; write %d failed: %w", written, len(input.Writes), failed+1, err)
}

type RedisDeleteInput struct {
	Database string `json:"database"`
	Key      string `json:"key"`
}

// RedisDelete removes a key regardless of its type.
func (m *Manager) RedisDelete(ctx context.Context, connection Connection, input RedisDeleteInput) (int64, error) {
	if strings.TrimSpace(input.Key) == "" {
		return 0, errors.New("key is required")
	}
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	return client.Del(ctx, input.Key).Result()
}

// RedisSnapshot is a key's exact state, for row-backup capture/restore. The
// value is DUMP's own serialization (Redis's internal RDB-like encoding),
// not a per-type preview: it round-trips any key type byte-for-byte,
// including its exact encoding, unlike parsing hash/list/set members back
// into literals would.
type RedisSnapshot struct {
	Existed bool
	Dump    string // base64 of the DUMP payload; empty when Existed is false
	TTLMs   int64  // 0 means no expiry
}

// RedisSnapshotKey captures a key's current state before a write or delete
// changes or removes it.
func (m *Manager) RedisSnapshotKey(ctx context.Context, connection Connection, key string) (RedisSnapshot, error) {
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return RedisSnapshot{}, err
	}
	defer cleanup()
	dump, err := client.Dump(ctx, key).Result()
	if err != nil {
		if err == goredis.Nil {
			return RedisSnapshot{Existed: false}, nil
		}
		return RedisSnapshot{}, err
	}
	ttl, err := client.PTTL(ctx, key).Result()
	if err != nil {
		return RedisSnapshot{}, err
	}
	var ms int64
	if ttl > 0 {
		ms = ttl.Milliseconds()
	}
	return RedisSnapshot{Existed: true, Dump: base64.StdEncoding.EncodeToString([]byte(dump)), TTLMs: ms}, nil
}

// RedisRestoreSnapshot puts a key back exactly as RedisSnapshotKey captured
// it: deleted if it did not exist yet, or restored with RESTORE (its exact
// bytes and TTL) otherwise.
func (m *Manager) RedisRestoreSnapshot(ctx context.Context, connection Connection, key string, snapshot RedisSnapshot) error {
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return err
	}
	defer cleanup()
	if !snapshot.Existed {
		return client.Del(ctx, key).Err()
	}
	raw, err := base64.StdEncoding.DecodeString(snapshot.Dump)
	if err != nil {
		return err
	}
	return client.RestoreReplace(ctx, key, time.Duration(snapshot.TTLMs)*time.Millisecond, string(raw)).Err()
}

// queueRedisPreview queues the command that previews a value on a pipeline
// and returns the reader to call after Exec. Collections show their first
// 100 members, strings their first 16 KiB (4,096 characters).
func queueRedisPreview(ctx context.Context, pipe goredis.Pipeliner, key, kind string) func() (json.RawMessage, error) {
	const capItems = 100
	marshal := func(v any, err error) (json.RawMessage, error) {
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(v)
		return raw, nil
	}
	switch kind {
	case "string":
		cmd := pipe.GetRange(ctx, key, 0, 16383)
		return func() (json.RawMessage, error) {
			v, err := cmd.Result()
			for len(v) > 0 && !utf8.ValidString(v) {
				v = v[:len(v)-1]
			}
			if len(v) > 4096 {
				v = string([]rune(v)[:min(len([]rune(v)), 4096)]) + "…"
			}
			return marshal(v, err)
		}
	case "hash":
		cmd := pipe.HScan(ctx, key, 0, "*", capItems)
		return func() (json.RawMessage, error) {
			v, _, err := cmd.Result()
			preview := make(map[string]string, min(capItems, len(v)/2))
			for i := 0; i+1 < len(v) && len(preview) < capItems; i += 2 {
				preview[redisPreviewText(v[i], 256)] = redisPreviewText(v[i+1], 4096)
			}
			return marshal(preview, err)
		}
	case "list":
		cmd := pipe.LRange(ctx, key, 0, capItems-1)
		return func() (json.RawMessage, error) { return marshal(cmd.Result()) }
	case "set":
		cmd := pipe.SRandMemberN(ctx, key, capItems)
		return func() (json.RawMessage, error) { return marshal(cmd.Result()) }
	case "zset":
		cmd := pipe.ZRangeWithScores(ctx, key, 0, capItems-1)
		return func() (json.RawMessage, error) { return marshal(cmd.Result()) }
	case "stream":
		cmd := pipe.XRevRangeN(ctx, key, "+", "-", capItems)
		return func() (json.RawMessage, error) { return marshal(cmd.Result()) }
	default:
		return func() (json.RawMessage, error) {
			return json.RawMessage(fmt.Sprintf("%q", "unsupported type: "+kind)), nil
		}
	}
}

func redisPreviewText(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value + "…"
}
