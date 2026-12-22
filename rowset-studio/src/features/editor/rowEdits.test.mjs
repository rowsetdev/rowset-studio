import assert from "node:assert/strict";
import test from "node:test";
import { deleteStatements, editTarget, insertStatements, sqlLiteral, updateStatements } from "./rowEdits.ts";

const origins = [
  { schema: "public", table: "customers", column: "id" },
  { schema: "public", table: "customers", column: "name" },
  null,
];
const pk = (schema, table) => (schema === "public" && table === "customers" ? ["id"] : null);

test("a result is editable only from one table with its whole key", () => {
  assert.deepEqual(editTarget(origins, pk)?.key, [0]);
  assert.equal(editTarget([origins[1], null], pk), null, "key column missing");
  assert.equal(editTarget([...origins, { schema: "public", table: "orders", column: "id" }], pk), null, "two tables");
  assert.equal(editTarget([{ schema: "public", table: "logs", column: "id" }], pk), null, "no primary key");
  assert.equal(editTarget(undefined, pk), null);
});

test("builds one UPDATE per changed row with quoted names and literals", () => {
  const target = editTarget(origins, pk);
  const statements = updateStatements("postgres", target, [
    { row: [7, "Ann", 1], values: new Map([[1, "O'Brien"]]) },
    { row: [8, "Bob", 2], values: new Map([[1, null], [0, "99"]]) },
  ]);
  assert.deepEqual(statements, [
    `UPDATE "public"."customers" SET "name" = 'O''Brien' WHERE "id" = 7`,
    `UPDATE "public"."customers" SET "name" = NULL WHERE "id" = 8`,
  ]);
});

test("literals follow each engine's rules", () => {
  // A backslash reads differently under NO_BACKSLASH_ESCAPES; hex does not.
  assert.equal(sqlLiteral("mysql", "a\\b'c"), "_utf8mb4 X'615c622763'");
  assert.equal(sqlLiteral("mariadb", "O'Neil"), "'O''Neil'");
  assert.equal(sqlLiteral("mssql", "Ş"), "N'Ş'");
  assert.equal(sqlLiteral("postgres", true), "TRUE");
  assert.equal(sqlLiteral("mariadb", false), "0");
  const target = { schema: "sales", table: "orders", columns: ["id", "total"], key: [0] };
  assert.deepEqual(updateStatements("mssql", target, [{ row: ["A1", 5], values: new Map([[1, "6"]]) }]), ["UPDATE [sales].[orders] SET [total] = N'6' WHERE [id] = N'A1'"]);
  assert.deepEqual(updateStatements("mysql", target, [{ row: [1, 5], values: new Map([[1, "6"]]) }]), ["UPDATE `sales`.`orders` SET `total` = '6' WHERE `id` = 1"]);
});

test("binary cells are written as hex literals", () => {
  const target = { schema: "", table: "files", columns: ["id", "data"], key: [0] };
  const edit = [{ row: [1, "\\x00"], values: new Map([[1, "\\x00ff"]]) }];
  assert.deepEqual(updateStatements("mysql", target, edit, ["INT", "VARBINARY"]), ["UPDATE `files` SET `data` = X'00ff' WHERE `id` = 1"]);
  assert.deepEqual(updateStatements("mssql", target, edit, ["INT", "VARBINARY"]), ["UPDATE [files] SET [data] = 0x00ff WHERE [id] = 1"]);
  assert.deepEqual(updateStatements("postgres", target, edit, ["INT4", "BYTEA"]), ["UPDATE \"files\" SET \"data\" = '\\x00ff' WHERE \"id\" = 1"]);
  // Text that merely looks like hex stays text.
  assert.deepEqual(updateStatements("mysql", target, edit, ["INT", "VARCHAR"]), ["UPDATE `files` SET `data` = _utf8mb4 X'5c7830306666' WHERE `id` = 1"]);
});

test("new rows become INSERTs and marked rows become DELETEs", () => {
  const target = { schema: "sales", table: "orders", columns: ["id", "total", "note"], key: [0] };
  const draft = new Map([[1, "9.5"], [2, null]]);
  assert.deepEqual(insertStatements("postgres", target, [draft]), ['INSERT INTO "sales"."orders" ("total", "note") VALUES (\'9.5\', NULL)']);
  // A row with nothing typed in is not written at all.
  assert.deepEqual(insertStatements("postgres", target, [new Map([[1, ""]])]), []);
  assert.deepEqual(deleteStatements("mysql", target, [[7, 1, "x"]]), ["DELETE FROM `sales`.`orders` WHERE `id` = 7"]);
  assert.deepEqual(deleteStatements("mssql", target, [[null, 1, "x"]]), ["DELETE FROM [sales].[orders] WHERE [id] IS NULL"]);
});
