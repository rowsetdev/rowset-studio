import assert from "node:assert/strict";
import test from "node:test";
import { createIndexSQL, dropIndexSQL, supportsIndexSQL } from "./indexSQL.ts";

test("index SQL preserves column order, direction, uniqueness and quoted identifiers", () => {
  assert.equal(createIndexSQL("postgres", "sales", "order.items", 'some"index', [{ name: "customer", direction: "DESC" }, { name: "status", direction: "ASC" }], true), 'CREATE UNIQUE INDEX "some""index"\nON "sales"."order.items" ("customer" DESC, "status" ASC);');
  assert.equal(createIndexSQL("mysql", "shop", "orders", "order_idx", [{ name: "x`y", direction: "ASC" }], false), "CREATE INDEX `order_idx`\nON `shop`.`orders` (`x``y` ASC);");
  assert.equal(createIndexSQL("mssql", "dbo", "orders", "idx", [{ name: "a]b", direction: "ASC" }], false), "CREATE INDEX [idx]\nON [dbo].[orders] ([a]]b] ASC);");
  assert.equal(createIndexSQL("sqlite", "main", "orders", "idx", [{ name: "id", direction: "ASC" }], false), 'CREATE INDEX "main"."idx"\nON "orders" ("id" ASC);');
});

test("drop index uses the database's own syntax", () => {
  assert.equal(dropIndexSQL("postgres", "sales", "orders", "idx"), 'DROP INDEX "sales"."idx";');
  assert.equal(dropIndexSQL("sqlite", "main", "orders", "idx"), 'DROP INDEX "main"."idx";');
  assert.equal(dropIndexSQL("mysql", "shop", "orders", "idx"), 'DROP INDEX `idx` ON `shop`.`orders`;');
  assert.equal(dropIndexSQL("mssql", "dbo", "orders", "idx"), 'DROP INDEX [idx] ON [dbo].[orders];');
});

test("invalid index definitions stay out of the SQL preview", () => {
  assert.equal(supportsIndexSQL("mongodb"), false);
  assert.throws(() => createIndexSQL("postgres", "public", "orders", "", [], false));
  assert.throws(() => createIndexSQL("postgres", "public", "orders", "idx", [], false));
  assert.throws(() => createIndexSQL("postgres", "public", "orders", "idx", [{ name: "id", direction: "ASC" }, { name: "id", direction: "DESC" }], false));
  assert.throws(() => createIndexSQL("mongodb", "db", "orders", "idx", [{ name: "id", direction: "ASC" }], false));
});
