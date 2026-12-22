import assert from "node:assert/strict";
import test from "node:test";
import { fieldPresence, fieldTypes } from "./mongoSchema.ts";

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
