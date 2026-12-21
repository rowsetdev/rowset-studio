import assert from "node:assert/strict";
import test from "node:test";
import { isRedisCommand, redisCommandArgs, redisReplyRows } from "./redisCommand.ts";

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
});
