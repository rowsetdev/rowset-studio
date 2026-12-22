/* global URL */
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { parsePlanFor } from "./executionflow/index.js";

// Fixtures are MongoDB 8 explain replies (executionStats) for 5,000 orders
// with an index on item, trimmed of server details.
const fixture = (name) => readFileSync(new URL(`./fixtures/${name}.json`, import.meta.url), "utf8");
const tree = (node) => [node.phys, ...node.children.map(tree)];

test("a classic find shows its stages with returned and examined counts", () => {
  const plan = parsePlanFor("mongodb", fixture("mongodb-find-ixscan"));
  assert.ok(plan.ok);
  const [statement] = plan.statements;
  assert.deepEqual(tree(statement.root), ["SORT", ["FETCH", ["IXSCAN item_1"]]]);
  const fetch = statement.root.children[0];
  assert.equal(fetch.actRows, 56);
  assert.equal(fetch.actRowsRead, 100);
  assert.equal(fetch.objTable, "orders");
  assert.match(fetch.predicate, /filter \{"qty":\{"\$gt":2\}\}/);
  assert.equal(fetch.children[0].objIndex, "item_1");
  assert.match(statement.text, /returned 56, 100 documents examined, 100 index keys examined/);
  assert.deepEqual(statement.findings.map((f) => f.title), ["In-memory sort"]);
});

test("a collection scan is flagged", () => {
  const [statement] = parsePlanFor("mongodb", fixture("mongodb-find-collscan")).statements;
  assert.deepEqual(tree(statement.root), ["LIMIT", ["COLLSCAN"]]);
  assert.equal(statement.root.children[0].actRowsRead, 697);
  assert.ok(statement.findings.some((f) => f.title === "Collection scan"));
});

test("an aggregation shows pipeline stages above the slot-based query plan", () => {
  const [statement] = parsePlanFor("mongodb", fixture("mongodb-aggregate-sbe")).statements;
  assert.deepEqual(tree(statement.root), ["$sort", ["GROUP", ["COLLSCAN"]]]);
  const scan = statement.root.children[0].children[0];
  assert.equal(scan.actRows, 3333);
  assert.equal(scan.actRowsRead, 5000);
  assert.equal(statement.root.actRows, 50);
  assert.equal(statement.root.costPct, 100);
});

test("a planner-only explain has a tree without counts; bad input is an error", () => {
  const planner = JSON.parse(fixture("mongodb-find-ixscan"));
  delete planner.executionStats;
  const [statement] = parsePlanFor("mongodb", JSON.stringify(planner)).statements;
  assert.equal(statement.root.actRows, undefined);
  assert.equal(statement.text, "MongoDB explain of shop.orders");
  assert.equal(parsePlanFor("mongodb", "{}").ok, false);
  assert.equal(parsePlanFor("mongodb", "not json").ok, false);
});
