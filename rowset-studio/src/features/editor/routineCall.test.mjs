import assert from "node:assert/strict";
import test from "node:test";
import { routineCall, splitArguments } from "./routineCall.ts";

test("commas inside a type do not split a parameter", () => {
  assert.deepEqual(splitArguments("a numeric(12,2), INOUT b enum('x,y','z'), c text"), ["a numeric(12,2)", "INOUT b enum('x,y','z')", "c text"]);
  assert.deepEqual(splitArguments(""), []);
});

test("each engine's call", () => {
  const args = "a integer, b text";
  assert.equal(routineCall("postgres", "public", { name: "close_orders", kind: "procedure", arguments: args }), 'CALL "public"."close_orders"(\n  NULL, /* a integer */\n  NULL /* b text */\n);');
  assert.equal(routineCall("postgres", "public", { name: "f", kind: "function" }), 'SELECT "public"."f"();');
  assert.equal(routineCall("postgres", "public", { name: "f", kind: "function", table: true }), 'SELECT * FROM "public"."f"();');
  assert.equal(routineCall("postgres", "public", { name: "f", kind: "function", arguments: "a integer, OUT b text" }), 'SELECT "public"."f"(\n  NULL /* a integer */\n);');
  assert.equal(routineCall("mysql", "shop", { name: "p", kind: "procedure", arguments: "OUT total int" }), "CALL `shop`.`p`(\n  @p1 /* OUT total int */\n);");
  assert.equal(routineCall("mssql", "dbo", { name: "p", kind: "procedure", arguments: "@id int, @name nvarchar" }), "EXEC [dbo].[p]\n  @id = NULL /* @id int */,\n  @name = NULL /* @name nvarchar */;");
  assert.equal(routineCall("clickhouse", "default", { name: "f", kind: "function" }), 'SELECT "f"();');
});
