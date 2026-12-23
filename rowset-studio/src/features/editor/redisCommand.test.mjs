import assert from "node:assert/strict";
import test from "node:test";
import { isRedisCommand, redisCommandArgs, redisKeyListing, redisReplyRows } from "./redisCommand.ts";

test("Redis commands are split like redis-cli splits them", () => {
  assert.deepEqual(redisCommandArgs('HSET user:1 name "Ada Lovelace" note \'it\'\'s\''.replace("''s'", "s'")), ["HSET", "user:1", "name", "Ada Lovelace", "note", "its"]);
  assert.deepEqual(redisCommandArgs('SET greeting "line\\nnext";'), ["SET", "greeting", "line\nnext"]);
  assert.throws(() => redisCommandArgs('SET a "open'), /Close the quoted word/);
  assert.throws(() => redisCommandArgs("   "), /Enter a Redis command/);
  assert.ok(isRedisCommand("LRANGE q 0 -1"));
  assert.ok(!isRedisCommand('{"pattern":"user:*"}'));
});

test("A list reply shows one item per row", () => {
  assert.deepEqual(redisReplyRows(["a", "b"]), { columns: ["#", "value"], rows: [[1, "a"], [2, "b"]] });
  assert.deepEqual(redisReplyRows(3), { columns: ["result"], rows: [[3]] });
  assert.deepEqual(redisReplyRows({ age: "36", name: "Ada" }), { columns: ["field", "value"], rows: [["age", "36"], ["name", "Ada"]] });
  assert.deepEqual(redisReplyRows(null), { columns: ["result"], rows: [[null]] });
  // Sorted sets WITHSCORES: member and score columns, from RESP3 pairs or a RESP2 flat list.
  assert.deepEqual(redisReplyRows([["a", 1.5], ["b", 2]], ["ZRANGE", "k", "0", "-1", "WITHSCORES"]), { columns: ["#", "member", "score"], rows: [[1, "a", 1.5], [2, "b", 2]] });
  assert.deepEqual(redisReplyRows(["a", "1.5", "b", "2"], ["zrevrange", "k", "0", "-1", "withscores"]), { columns: ["#", "member", "score"], rows: [[1, "a", 1.5], [2, "b", 2]] });
  assert.deepEqual(redisReplyRows(["a", "b"], ["ZRANGE", "k", "0", "-1"]), { columns: ["#", "value"], rows: [[1, "a"], [2, "b"]] });
});

test("INFO, CLIENT LIST and SLOWLOG GET read as tables", () => {
  assert.deepEqual(redisReplyRows("# Server\r\nredis_version:7.4.1\r\nos:Linux 6.1:x86\r\n\r\n# Keyspace\r\ndb0:keys=2,expires=0\r\n", ["info"]), {
    columns: ["section", "field", "value"],
    rows: [["Server", "redis_version", "7.4.1"], ["Server", "os", "Linux 6.1:x86"], ["Keyspace", "db0", "keys=2,expires=0"]],
  });
  assert.deepEqual(redisReplyRows("id=3 addr=127.0.0.1:5 name= cmd=client|list\nid=4 addr=127.0.0.1:6 cmd=get\n", ["CLIENT", "list"]), {
    columns: ["id", "addr", "name", "cmd"],
    rows: [["3", "127.0.0.1:5", "", "client|list"], ["4", "127.0.0.1:6", null, "get"]],
  });
  assert.deepEqual(redisReplyRows([[1, 1797905529, 6, ["HGET", "user:1", "age"], "127.0.0.1:32890", ""]], ["SLOWLOG", "GET", "50"]), {
    columns: ["id", "started", "duration_us", "command", "client", "client_name"],
    rows: [[1, "2026-12-22T02:12:09.000Z", 6, "HGET user:1 age", "127.0.0.1:32890", null]],
  });
  // Other commands keep the generic shapes; a string INFO reply is the only one parsed.
  assert.deepEqual(redisReplyRows("hello", ["GET", "k"]), { columns: ["result"], rows: [["hello"]] });
});

test("KEYS and SCAN 0 MATCH become a key listing, as in the shell", () => {
  assert.equal(redisKeyListing(["keys", "user:*"]), "user:*");
  assert.equal(redisKeyListing(["SCAN", "0", "match", "a*"]), "a*");
  assert.equal(redisKeyListing(["SCAN", "17", "MATCH", "a*"]), null);
  assert.equal(redisKeyListing(["SCAN", "0", "MATCH", "a*", "COUNT", "5"]), null);
  assert.equal(redisKeyListing(["KEYS"]), null);
  assert.equal(redisKeyListing(["GET", "k"]), null);
});
