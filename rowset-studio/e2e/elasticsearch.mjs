/* global process, setTimeout, console, fetch */
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { createServer } from "node:net";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

// Kibana Dev Tools requests typed in Studio's editor: create an index, add
// documents with _bulk, a search shown as rows of _id and fields, and the
// refusals of a match_all _delete_by_query and of cluster administration.
// Set ROWSET_E2E_ELASTICSEARCH_PORT to use a running server.
const root = resolve(import.meta.dirname, "../..");
const image = JSON.parse(await readFile(join(root, "scripts/audit/images.lock.json"), "utf8")).elasticsearch;
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-elasticsearch-browser-"));
const name = `rowset-browser-elasticsearch-${process.pid}`;
let desktop;
let elastic;
const index = `e2e-shop-${process.pid}`;
let browser;
function docker(...args) { return execFileSync("docker", args, { encoding: "utf8", timeout: 30000 }).trim(); }
async function waitFor(predicate, label, attempts = 120) {
  for (let i = 0; i < attempts; i++) {
    try { const value = await predicate(); if (value) return value; } catch { /* service still starting */ }
    await new Promise(resolve => setTimeout(resolve, 250));
  }
  throw new Error(`${label} did not become ready`);
}
async function freePort() {
  const server = createServer();
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const port = server.address().port;
  await new Promise(resolve => server.close(resolve));
  return port;
}
try {
  let port = Number(process.env.ROWSET_E2E_ELASTICSEARCH_PORT || 0);
  if (!port) {
    port = await freePort();
    docker("run", "-d", "--name", name, "--memory=1500m", "-e", "discovery.type=single-node", "-e", "xpack.security.enabled=false", "-e", "ES_JAVA_OPTS=-Xms512m -Xmx512m", "-p", `127.0.0.1:${port}:9200`, image);
  }
  elastic = async (path, init) => (await fetch(`http://127.0.0.1:${port}${path}`, init)).json();
  await waitFor(() => elastic("/").then(info => info.version), "Elasticsearch", 480);
  desktop = spawn(binary, ["desktop"], { env: { ...process.env, ROWSET_DESKTOP_DIR: directory, ROWSET_SECRET_STORE: "file", ROWSET_DESKTOP_NO_BROWSER: "1", ROWSET_DETACHED: "1" }, stdio: "ignore" });
  const state = await waitFor(async () => JSON.parse(await readFile(join(directory, "instance.json"), "utf8")), "desktop");
  const base = `http://127.0.0.1:${state.port}`;
  async function request(path, method = "GET", body, authorization) {
    const response = await fetch(base + path, { method, headers: { ...(body ? { "content-type": "application/json" } : {}), ...(authorization ? { authorization } : {}) }, body: body ? JSON.stringify(body) : undefined });
    const data = await response.json();
    assert.ok(response.ok, `${method} ${path}: ${JSON.stringify(data)}`);
    return data;
  }
  const opened = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  const auth = await request("/api/auth/local", "POST", { ticket: opened.ticket });
  await request("/api/connections", "POST", { name: "Elasticsearch browser fixture", engine: "elasticsearch", host: "127.0.0.1", port, environment: "dev", tlsMode: "disable" }, `Bearer ${auth.accessToken}`);
  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage();
  await page.goto(`${base}/connections?desktop=browser-elasticsearch#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: /Elasticsearch browser fixture/ }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  async function run(text) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.press("Backspace");
    // insertText: typing would let the editor auto-close braces and quotes.
    await page.keyboard.insertText(text);
    await page.getByRole("button", { name: /^Run/ }).first().click();
  }
  await run(`PUT /${index}\n{"mappings":{"properties":{"name":{"type":"keyword"},"qty":{"type":"integer"}}}}`);
  await waitFor(() => elastic(`/${index}`).then(info => info[index]), "PUT index from Studio");
  await run(`POST /_bulk?refresh=true\n{"index":{"_index":"${index}","_id":"1"}}\n{"name":"Lamp","qty":1}\n{"index":{"_index":"${index}","_id":"2"}}\n{"name":"Desk","qty":2}`);
  await waitFor(() => elastic(`/${index}/_count`).then(count => count.count === 2), "_bulk from Studio");
  await run(`GET /${index}/_search\n{"query":{"term":{"name":"Desk"}}}`);
  // Elasticsearch results open in the JSON view: one object per hit.
  try { await page.getByText('"_id": "2"').first().waitFor({ timeout: 10000 }); }
  catch (error) { console.log("diagnostics:", (await page.locator("body").innerText()).slice(-3000).replace(/\n/g, " | ")); throw error; }
  assert.ok(!(await page.getByText('"_id": "1"').count()), "the term query returned the lamp too");
  await run(`POST /${index}/_delete_by_query\n{"query":{"match_all":{}}}`);
  await page.getByText(/DELETE without WHERE/).first().waitFor();
  assert.equal((await elastic(`/${index}/_count`)).count, 2, "a refused _delete_by_query removed documents");
  await run('PUT /_cluster/settings\n{"persistent":{}}');
  await page.getByText(/cluster administration/).first().waitFor();
  console.log("Elasticsearch browser E2E passed: PUT index, _bulk, search rows, match_all _delete_by_query refused, cluster administration refused");
} finally {
  await browser?.close();
  await elastic?.(`/${index}`, { method: "DELETE" }).catch(() => {});
  if (desktop && desktop.exitCode === null) desktop.kill("SIGTERM");
  if (!process.env.ROWSET_E2E_ELASTICSEARCH_PORT) { try { docker("rm", "-fv", name); } catch { /* never started */ } }
  await rm(directory, { recursive: true, force: true });
}
