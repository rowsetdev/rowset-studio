import { test } from "node:test";
import assert from "node:assert/strict";
import { chartKey, forgetChart, loadChart, saveChart } from "./chartStore.ts";
import { defaultConfig } from "./chartData.ts";

function memory() {
  const map = new Map();
  return { getItem: k => (map.has(k) ? map.get(k) : null), setItem: (k, v) => map.set(k, String(v)), removeItem: k => map.delete(k), map };
}

test("chart keys ignore whitespace and a trailing semicolon, not the engine", () => {
  assert.equal(chartKey("duckdb", "select 1;"), chartKey("duckdb", "  select\n 1 "));
  assert.notEqual(chartKey("duckdb", "select 1"), chartKey("postgres", "select 1"));
  assert.notEqual(chartKey("duckdb", "select 1"), chartKey("duckdb", "select 2"));
});

test("saves, loads and forgets a chart", () => {
  const storage = memory();
  const config = { ...defaultConfig(), type: "pie" };
  saveChart("k", { config, source: "database", layout: "split" }, storage, 5);
  assert.deepEqual(loadChart("k", storage), { config, source: "database", layout: "split", at: 5 });
  forgetChart("k", storage);
  assert.equal(loadChart("k", storage), null);
});

test("keeps the newest 200 charts and survives bad storage", () => {
  const storage = memory();
  for (let i = 0; i < 205; i++) saveChart(`k${i}`, { config: defaultConfig(), source: "loaded", layout: "chart" }, storage, i);
  assert.equal(loadChart("k0", storage), null);
  assert.equal(loadChart("k4", storage), null);
  assert.ok(loadChart("k5", storage));
  assert.ok(loadChart("k204", storage));
  storage.setItem("rowset.charts", "{not json");
  assert.equal(loadChart("k5", storage), null);
});
