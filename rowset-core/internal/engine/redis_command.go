package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	goredis "github.com/redis/go-redis/v9"
)

// RedisCommandClass says what a Redis command does, for the guardrails:
// read, write one key (Key), delete keys, or delete every key (flush).
type RedisCommandClass string

const (
	RedisRead   RedisCommandClass = "read"
	RedisWrite  RedisCommandClass = "write"
	RedisDelete RedisCommandClass = "delete"
	RedisFlush  RedisCommandClass = "flush"
)

// redisCommands lists the data commands Rowset runs, by what they do.
// Anything else - server administration (CONFIG, SHUTDOWN, ACL, CLIENT),
// scripts (EVAL), blocking reads (BLPOP, XREAD BLOCK), pub/sub, MULTI, and
// KEYS, which stalls a large server - is refused rather than guessed at.
var redisCommands = func() map[string]RedisCommandClass {
	classes := map[string]RedisCommandClass{}
	for _, name := range strings.Fields(`GET MGET STRLEN GETRANGE SUBSTR GETBIT BITCOUNT BITPOS
		HGET HMGET HGETALL HKEYS HVALS HLEN HEXISTS HSTRLEN HRANDFIELD HSCAN
		LRANGE LLEN LINDEX LPOS SMEMBERS SCARD SISMEMBER SMISMEMBER SRANDMEMBER SINTER SUNION SDIFF SSCAN
		ZRANGE ZREVRANGE ZRANGEBYSCORE ZREVRANGEBYSCORE ZRANGEBYLEX ZREVRANGEBYLEX ZSCORE ZMSCORE ZCARD ZRANK ZREVRANK ZCOUNT ZLEXCOUNT ZSCAN
		XRANGE XREVRANGE XLEN TTL PTTL EXPIRETIME PEXPIRETIME TYPE EXISTS DBSIZE INFO PING TIME ECHO SCAN PFCOUNT LASTSAVE`) {
		classes[name] = RedisRead
	}
	for _, name := range strings.Fields(`SET SETEX PSETEX SETNX SETRANGE APPEND GETSET GETDEL GETEX INCR INCRBY INCRBYFLOAT DECR DECRBY SETBIT
		HSET HSETNX HMSET HDEL HINCRBY HINCRBYFLOAT LPUSH RPUSH LPUSHX RPUSHX LPOP RPOP LSET LREM LTRIM LINSERT
		SADD SREM SPOP ZADD ZREM ZINCRBY ZPOPMIN ZPOPMAX ZREMRANGEBYSCORE ZREMRANGEBYRANK ZREMRANGEBYLEX
		XADD XDEL XTRIM EXPIRE PEXPIRE EXPIREAT PEXPIREAT PERSIST PFADD MSET MSETNX RENAME RENAMENX COPY`) {
		classes[name] = RedisWrite
	}
	classes["DEL"], classes["UNLINK"] = RedisDelete, RedisDelete
	classes["FLUSHDB"], classes["FLUSHALL"] = RedisFlush, RedisFlush
	return classes
}()

// redisDiagnostics are the read-only subcommands of server commands that
// Redis Insight's and redis-cli's diagnostics use. The rest of these
// commands (SLOWLOG RESET, CLIENT KILL, MEMORY PURGE, LATENCY RESET) change
// server state and stay refused, and so does CONFIG: CONFIG GET returns
// secrets such as requirepass. MEMORY USAGE names a key; the others none.
var redisDiagnostics = map[string]map[string]bool{
	"SLOWLOG": {"GET": true, "LEN": true},
	"MEMORY":  {"USAGE": true, "STATS": true, "DOCTOR": true},
	"CLIENT":  {"LIST": true, "INFO": true},
	"LATENCY": {"LATEST": true, "DOCTOR": true, "HISTORY": true},
}

// ClassifyRedisCommand reports what args would do and the keys it names.
// Commands outside Rowset's data commands are an error naming them.
func ClassifyRedisCommand(args []string) (RedisCommandClass, []string, error) {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return "", nil, errors.New("enter a Redis command")
	}
	verb := strings.ToUpper(args[0])
	if subcommands, ok := redisDiagnostics[verb]; ok {
		if len(args) < 2 || !subcommands[strings.ToUpper(args[1])] {
			return "", nil, fmt.Errorf("%s: Rowset runs only the read-only subcommands %s", verb, strings.Join(slices.Sorted(maps.Keys(subcommands)), ", "))
		}
		if strings.EqualFold(args[1], "USAGE") {
			if len(args) < 3 {
				return "", nil, errors.New("MEMORY USAGE needs a key")
			}
			return RedisRead, []string{args[2]}, nil
		}
		return RedisRead, nil, nil
	}
	class, ok := redisCommands[verb]
	if !ok {
		if verb == "KEYS" {
			return "", nil, errors.New("KEYS blocks the server while it walks every key; use SCAN 0 MATCH pattern")
		}
		return "", nil, fmt.Errorf("%s is not one of the data commands Rowset runs", verb)
	}
	var keys []string
	switch {
	case class == RedisFlush || verb == "DBSIZE" || verb == "INFO" || verb == "PING" || verb == "TIME" || verb == "ECHO" || verb == "LASTSAVE" || verb == "SCAN":
	case verb == "MSET" || verb == "MSETNX":
		if len(args) < 3 || len(args)%2 == 0 {
			return "", nil, fmt.Errorf("%s needs key value pairs", verb)
		}
		for index := 1; index < len(args); index += 2 {
			keys = append(keys, args[index])
		}
	case class == RedisDelete || verb == "MGET" || verb == "EXISTS" || verb == "SINTER" || verb == "SUNION" || verb == "SDIFF" || verb == "PFCOUNT":
		keys = append(keys, args[1:]...)
	case verb == "RENAME" || verb == "RENAMENX" || verb == "COPY":
		if len(args) < 3 {
			return "", nil, fmt.Errorf("%s needs a source and a destination key", verb)
		}
		keys = append(keys, args[1], args[2])
	default:
		if len(args) > 1 {
			keys = append(keys, args[1])
		}
	}
	if class != RedisFlush && verb != "DBSIZE" && verb != "INFO" && verb != "PING" && verb != "TIME" && verb != "ECHO" && verb != "LASTSAVE" && verb != "SCAN" && len(keys) == 0 {
		return "", nil, fmt.Errorf("%s needs a key", verb)
	}
	if class == RedisFlush && len(args) > 2 {
		return "", nil, fmt.Errorf("%s takes at most ASYNC or SYNC", verb)
	}
	return class, keys, nil
}

// RedisCommand runs one classified data command and returns its reply as
// JSON values: strings, numbers, nil, arrays and objects. Arrays longer
// than limit are cut to it, and truncated says so.
func (m *Manager) RedisCommand(ctx context.Context, connection Connection, args []string, limit int) (any, bool, error) {
	if _, _, err := ClassifyRedisCommand(args); err != nil {
		return nil, false, err
	}
	client, cleanup, err := redisClient(ctx, connection)
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	values := make([]any, len(args))
	for index, arg := range args {
		values[index] = arg
	}
	reply, err := client.Do(ctx, values...).Result()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	truncated := false
	return redisReplyValue(reply, limit, &truncated), truncated, nil
}

func redisReplyValue(reply any, limit int, truncated *bool) any {
	switch value := reply.(type) {
	case []any:
		if limit > 0 && len(value) > limit {
			value, *truncated = value[:limit], true
		}
		items := make([]any, len(value))
		for index, item := range value {
			items[index] = redisReplyValue(item, limit, truncated)
		}
		return items
	case map[any]any:
		object := make(map[string]any, len(value))
		for key, item := range value {
			object[fmt.Sprint(key)] = redisReplyValue(item, limit, truncated)
		}
		return object
	case float64:
		// RESP3 doubles: JSON has no infinity, and a whole number would read
		// back as an integer, so keep the decimal point.
		switch {
		case math.IsInf(value, 1):
			return "inf"
		case math.IsInf(value, -1):
			return "-inf"
		case math.IsNaN(value):
			return "nan"
		}
		text := strconv.FormatFloat(value, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return json.Number(text)
	case map[string]string:
		object := make(map[string]any, len(value))
		for key, item := range value {
			object[key] = item
		}
		return object
	case error:
		return value.Error()
	default:
		return value
	}
}
