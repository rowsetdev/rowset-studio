import assert from "node:assert/strict";
import test from "node:test";
import { foldSchemaSearch, schemaMatchesSearch, tableMatchesSearch } from "./schemaSearch.ts";

const orders = { name: "Siparişler", columns: [{ name: "müşteri_id", dataType: "integer", nullable: false }], indexes: [{ name: "ix_paid_orders", columns: ["status DESC"], includedColumns: ["note"] }] };
const metadata = { schemas: [{ name: "satış", tables: [orders], views: [], routines: [{ name: "refresh_sales", kind: "procedure" }], triggers: [{ name: "audit_insert", table: orders.name }], sequences: [{ name: "order_number" }] }] };
test("schema search includes cached tables, columns and indexes with original names intact", () => {
  for (const search of ["SIPARIS", "musteri", "ix_paid", "status", "note", "satıs.siparis"]) assert.ok(schemaMatchesSearch(metadata, search), search);
  assert.equal(orders.name, "Siparişler");
  assert.equal(schemaMatchesSearch(metadata, "missing"), false);
  assert.equal(tableMatchesSearch("satış", orders, "ix_paid"), true);
});
test("search includes routine, trigger and sequence names and does not invent unloaded metadata", () => {
  for (const search of ["refresh_sales", "audit_insert", "order_number"]) assert.ok(schemaMatchesSearch(metadata, search));
  assert.equal(schemaMatchesSearch(undefined, "orders"), false);
  assert.equal(schemaMatchesSearch(metadata, ""), false);
  assert.equal(foldSchemaSearch("İstanbul Café"), "istanbul cafe");
});
