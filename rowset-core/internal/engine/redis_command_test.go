package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestClassifyRedisCommand(t *testing.T) {
	tests := []struct {
		args  string
		class RedisCommandClass
		keys  []string
		err   string
	}{
		{"get greeting", RedisRead, []string{"greeting"}, ""},
		{"HGETALL user:1", RedisRead, []string{"user:1"}, ""},
		{"MGET a b", RedisRead, []string{"a", "b"}, ""},
		{"DBSIZE", RedisRead, nil, ""},
		{"SCAN 0 MATCH user:* COUNT 10", RedisRead, nil, ""},
		{"HSET user:1 name ada age 36", RedisWrite, []string{"user:1"}, ""},
		{"MSET a 1 b 2", RedisWrite, []string{"a", "b"}, ""},
		{"RENAME a b", RedisWrite, []string{"a", "b"}, ""},
		{"DEL a b", RedisDelete, []string{"a", "b"}, ""},
		{"FLUSHDB", RedisFlush, nil, ""},
		{"KEYS *", "", nil, "use SCAN"},
		{"CONFIG SET maxmemory 1", "", nil, "CONFIG is not one"},
		{"EVAL return 1 0", "", nil, "EVAL is not one"},
		{"BLPOP q 0", "", nil, "BLPOP is not one"},
		{"GET", "", nil, "needs a key"},
		{"MSET a", "", nil, "key value pairs"},
	}
	for _, test := range tests {
		class, keys, err := ClassifyRedisCommand(strings.Fields(test.args))
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) {
				t.Errorf("%s: error %v, want %q", test.args, err, test.err)
			}
			continue
		}
		if err != nil || class != test.class || !reflect.DeepEqual(keys, test.keys) {
			t.Errorf("%s: %s %v %v", test.args, class, keys, err)
		}
	}
}

func TestRedisReplyValueCutsLongArrays(t *testing.T) {
	truncated := false
	value := redisReplyValue([]any{"a", []any{int64(1), int64(2), int64(3)}, "c"}, 2, &truncated)
	if !truncated || !reflect.DeepEqual(value, []any{"a", []any{int64(1), int64(2)}}) {
		t.Fatalf("%v %v", value, truncated)
	}
}
