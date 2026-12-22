import assert from "node:assert/strict";
import test from "node:test";
import { fieldPresence, fieldTypes, indexUsage } from "./mongoSchema.ts";

test("a field with one type shows only its name", () => {
  assert.equal(fieldTypes({ path: "_id", count: 10, types: [{ type: "ObjectId", count: 10 }] }), "ObjectId");
});

test("mixed types show their share of the documents that hold the field", () => {
  assert.equal(fieldTypes({ path: "price", count: 200, types: [{ type: "Double", count: 199 }, { type: "String", count: 1 }] }), "Double 100% · String <1%");
  assert.equal(fieldTypes({ path: "name", count: 4, types: [{ type: "String", count: 3 }, { type: "Null", count: 1 }] }), "String 75% · Null 25%");
});

test("presence is the share of sampled documents", () => {
  const field = { path: "notes", count: 1, types: [{ type: "Document", count: 1 }] };
  assert.equal(fieldPresence(field, 4), "25%");
  assert.equal(fieldPresence(field, 1000), "<1%");
  assert.equal(fieldPresence(field, 0), "0%");
});

test("index usage reads like Compass's Indexes tab", () => {
  assert.equal(indexUsage(undefined), "");
  assert.equal(indexUsage({ ops: 0, since: "2026-12-22T01:45:02Z", size: 4096 }), "Never used since 22 Dec 2026 · 4 KB");
  assert.equal(indexUsage({ ops: 1, size: 3 * 1024 * 1024 }), "Used 1 time · 3.0 MB");
  assert.equal(indexUsage({ ops: 12345, since: "2026-01-05T00:00:00Z", size: 5 * 1024 ** 3 }), "Used 12,345 times since 5 Jan 2026 · 5.00 GB");
  assert.equal(indexUsage({ ops: 2 }), "Used 2 times");
});
