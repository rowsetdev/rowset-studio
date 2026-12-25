/* global Response */
import assert from "node:assert/strict";
import { beforeEach, test } from "node:test";

const values = new Map();
globalThis.localStorage = { getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, String(value)), removeItem: key => values.delete(key) };
const { setApiTransport } = await import("../lib/api.ts");
const { browserGridSettings, changeGridSettings, loadGridSettings, useGridSettings } = await import("../stores/gridSettings.ts");
const json = (body, status = 200) => new Response(JSON.stringify(body), { status });
const shown = () => { const { density, digitGroups, unsaved } = useGridSettings.getState(); return { density, digitGroups, unsaved }; };

beforeEach(() => {
  values.clear();
  useGridSettings.setState({ density: "default", digitGroups: false, unsaved: false });
});

test("the names of 0.1.21 are read as the levels they were", () => {
  const read = entries => browserGridSettings({ getItem: key => entries[key] ?? null });
  assert.equal(read({}), null);
  assert.deepEqual(read({ "rowset.editor.gridDensity": "dense" }), { density: "compact", digitGroups: false });
  assert.deepEqual(read({ "rowset.editor.gridDensity": "compact", "rowset.editor.gridDigitGroups": "on" }), { density: "default", digitGroups: true });
  assert.deepEqual(read({ "rowset.editor.gridDensity": "comfortable" }), { density: "roomy", digitGroups: false });
  assert.deepEqual(read({ "rowset.editor.grid": "{broken", "rowset.editor.gridDigitGroups": "on" }), { density: "default", digitGroups: true });
});

test("what Rowset stored wins over an empty browser", async () => {
  setApiTransport(async () => json({ saved: true, density: "roomy", digitGroups: true }));
  await loadGridSettings();
  assert.deepEqual(shown(), { density: "roomy", digitGroups: true, unsaved: false });
});

test("a choice only the browser knows is stored once", async () => {
  values.set("rowset.editor.gridDensity", "dense");
  const sent = [];
  setApiTransport(async (path, init) => { if (init.method !== "PUT") return json({ saved: false, density: "default", digitGroups: false }); sent.push(JSON.parse(init.body)); return json({}); });
  await loadGridSettings();
  assert.deepEqual(sent, [{ density: "compact", digitGroups: false }]);
  assert.equal(shown().density, "compact");
});

test("a late answer does not undo a change", async () => {
  let answer;
  setApiTransport((path, init) => init.method === "PUT" ? Promise.resolve(json({})) : new Promise(resolve => { answer = resolve; }));
  const loading = loadGridSettings();
  await changeGridSettings({ density: "roomy" });
  answer(json({ saved: true, density: "compact", digitGroups: true }));
  await loading;
  assert.deepEqual(shown(), { density: "roomy", digitGroups: false, unsaved: false });
});

test("a change that could not be stored still applies, and says so", async () => {
  setApiTransport(async () => json({ error: { code: "NOT_FOUND", message: "no" } }, 404));
  await loadGridSettings();
  await changeGridSettings({ digitGroups: true });
  assert.deepEqual(shown(), { density: "default", digitGroups: true, unsaved: true });
});
