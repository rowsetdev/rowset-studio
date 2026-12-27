package engine

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"math"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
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
		{"COPY a b DB 1 REPLACE", RedisWrite, []string{"a", "b"}, ""},
		{"COPY a b DB", "", nil, "needs a database index"},
		{"COPY a b DB -1", "", nil, "between 0 and 15"},
		{"COPY a b DB 16", "", nil, "between 0 and 15"},
		{"COPY a b DB not-a-db", "", nil, "between 0 and 15"},
		{"COPY a b BAD 1", "", nil, "unsupported COPY option"},
		{"DEL a b", RedisDelete, []string{"a", "b"}, ""},
		{"FLUSHDB", RedisFlush, nil, ""},
		{"KEYS *", "", nil, "use SCAN"},
		{"CONFIG SET maxmemory 1", "", nil, "CONFIG is not one"},
		{"EVAL return 1 0", "", nil, "EVAL is not one"},
		{"BLPOP q 0", "", nil, "BLPOP is not one"},
		{"GET", "", nil, "needs a key"},
		{"MSET a", "", nil, "key value pairs"},
		{"SLOWLOG GET 50", RedisRead, nil, ""},
		{"slowlog len", RedisRead, nil, ""},
		{"MEMORY STATS", RedisRead, nil, ""},
		{"MEMORY USAGE user:1 SAMPLES 0", RedisRead, []string{"user:1"}, ""},
		{"CLIENT LIST", RedisRead, nil, ""},
		{"LATENCY LATEST", RedisRead, nil, ""},
		{"SLOWLOG RESET", "", nil, "read-only subcommands GET, LEN"},
		{"CLIENT KILL ID 7", "", nil, "read-only subcommands INFO, LIST"},
		{"MEMORY PURGE", "", nil, "read-only"},
		{"MEMORY USAGE", "", nil, "needs a key"},
		{"SLOWLOG", "", nil, "read-only"},
		{"CONFIG GET requirepass", "", nil, "CONFIG is not one"},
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

func TestRedisReadHonorsContextDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// A server that accepts TCP but never answers must not hold a read
		// for the client's 24-hour socket timeout. Bound a broken test too.
		timer := time.AfterFunc(time.Second, func() { _ = conn.Close() })
		defer timer.Stop()
		_, _ = io.Copy(io.Discard, conn)
	}()
	host, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	client, tunnel, err := openRedisClient(t.Context(), Connection{Host: host, Port: port, TLS: TLSSettings{Mode: TLSDisable}})
	if err != nil {
		t.Fatal(err)
	}
	if tunnel != nil {
		t.Fatal("unexpected SSH tunnel")
	}
	t.Cleanup(func() { _ = client.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = client.Get(ctx, "key").Err()
	if err == nil || time.Since(started) > 750*time.Millisecond {
		t.Fatalf("read ignored its deadline: elapsed=%s error=%v", time.Since(started), err)
	}
}

func TestRedisReplyValueCapsObjects(t *testing.T) {
	for _, reply := range []any{
		map[any]any{"c": "3", "a": "1", "b": "2"},
		map[string]string{"c": "3", "a": "1", "b": "2"},
	} {
		var truncated bool
		got := redisReplyValue(reply, 2, &truncated)
		if !truncated || !reflect.DeepEqual(got, map[string]any{"a": "1", "b": "2"}) {
			t.Fatalf("object was not capped: %v, %v", got, truncated)
		}
	}
}

func TestRedisScanCapsKeepCursorsAndPairs(t *testing.T) {
	for _, test := range []struct {
		args  []string
		items []any
		want  []any
	}{
		{[]string{"SCAN", "0"}, []any{"a", "b"}, []any{"a"}},
		{[]string{"SSCAN", "key", "0"}, []any{"a", "b"}, []any{"a"}},
		{[]string{"HSCAN", "key", "0"}, []any{"a", "1", "b", "2"}, []any{"a", "1"}},
		{[]string{"HSCAN", "key", "0", "NOVALUES"}, []any{"a", "b"}, []any{"a"}},
		{[]string{"ZSCAN", "key", "0"}, []any{[]any{"a", "1"}, []any{"b", "2"}}, []any{[]any{"a", "1"}}},
	} {
		var truncated bool
		got := redisCommandReplyValue([]any{"42", test.items}, test.args, 1, &truncated)
		if !truncated || !reflect.DeepEqual(got, []any{"42", test.want}) {
			t.Fatalf("%v: reply=%v truncated=%v", test.args, got, truncated)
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

func TestRedisDialerNamesATLSHandshakeTheServerNeverAnswers(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.Copy(io.Discard, conn) // a plaintext server waiting for a newline
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	dial := redisDialer((&net.Dialer{}).DialContext, &tls.Config{InsecureSkipVerify: true})
	_, err = dial(ctx, "tcp", listener.Addr().String())
	if err == nil || !strings.Contains(err.Error(), "TLS mode to disable") {
		t.Fatalf("handshake error = %v", err)
	}
}

func TestRedisReplyValueKeepsDoublesEncodable(t *testing.T) {
	var truncated bool
	reply := redisReplyValue([]any{1.0, 2.5, math.Inf(1), math.Inf(-1)}, 10, &truncated)
	data, err := json.Marshal(reply)
	if err != nil || string(data) != `[1.0,2.5,"inf","-inf"]` {
		t.Fatalf("doubles = %s, %v", data, err)
	}
}
