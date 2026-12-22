/* global process, setTimeout, console, fetch */
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { createServer } from "node:net";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

// CQL typed in Studio's editor: NULL cells read as NULL (not 0 or ""), an
// UPDATE runs, and DELETE without WHERE is refused. Set
// ROWSET_E2E_CASSANDRA_PORT to use a running server instead of a container.
const root = resolve(import.meta.dirname, "../..");
const image = JSON.parse(await readFile(join(root, "scripts/audit/images.lock.json"), "utf8")).cassandra;
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-cassandra-browser-"));
const name = `rowset-browser-cassandra-${process.pid}`;
let desktop;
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
  let port = Number(process.env.ROWSET_E2E_CASSANDRA_PORT || 0);
  const cql = (statement) => docker("exec", name, "cqlsh", "-e", statement);
  if (!port) {
    port = await freePort();
    docker("run", "-d", "--name", name, "--memory=1500m", "-e", "MAX_HEAP_SIZE=512M", "-e", "HEAP_NEWSIZE=128M", "-p", `127.0.0.1:${port}:9042`, image);
    await waitFor(() => cql("DESCRIBE KEYSPACES") !== undefined, "Cassandra", 480);
  }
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
  const bearer = `Bearer ${auth.accessToken}`;
  // A throwaway workspace: let the fixture drop what it creates.
  await request("/api/policies/deny_drop", "PATCH", { enabled: false }, bearer);
  const connection = await request("/api/connections", "POST", { name: "Cassandra browser fixture", engine: "cassandra", host: "127.0.0.1", port, database: "e2e_shop", environment: "dev", tlsMode: "disable" }, bearer);
  const setup = (query) => request(`/api/connections/${connection.id}/cassandra/query`, "POST", { query, keyspace: "system", limit: 10 }, bearer);
  await setup("CREATE KEYSPACE IF NOT EXISTS e2e_shop WITH replication = {'class':'SimpleStrategy','replication_factor':1}");
  await setup("DROP TABLE IF EXISTS e2e_shop.items");
  await setup("CREATE TABLE e2e_shop.items (id int PRIMARY KEY, name text, qty int)");
  await setup("INSERT INTO e2e_shop.items (id, name) VALUES (1, 'Lamp')");
  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage();
  await page.goto(`${base}/connections?desktop=browser-cassandra#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: /Cassandra browser fixture/ }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  async function run(statement) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.press("Backspace");
    await page.keyboard.type(statement);
    await page.getByRole("button", { name: /^Run/ }).first().click();
  }
  await run("SELECT id, name, qty FROM items");
  const lamp = page.getByRole("row", { name: /Lamp/ });
  try { await lamp.waitFor({ timeout: 15000 }); }
  catch (error) { console.log("diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }
  const cells = (await lamp.innerText()).split(/\t|\n/);
  assert.ok(cells.some((cell) => /NULL/i.test(cell)), `qty should read NULL, got ${JSON.stringify(cells)}`);
  assert.ok(!cells.some((cell) => cell.trim() === "0"), `a NULL qty read as 0: ${JSON.stringify(cells)}`);
  await run("UPDATE items SET qty = 4 WHERE id = 1");
  await waitFor(async () => (await setup("SELECT qty FROM e2e_shop.items WHERE id = 1")).rows?.[0]?.[0] === 4, "UPDATE from Studio");
  await run("DELETE FROM items");
  await page.getByText(/DELETE without WHERE/).first().waitFor();
  assert.equal((await setup("SELECT count(*) FROM e2e_shop.items")).rows[0][0], 1, "a refused DELETE removed rows");
  await setup("DROP KEYSPACE e2e_shop");
  console.log("Cassandra browser E2E passed: NULL reads as NULL, UPDATE runs, DELETE without WHERE refused");
} finally {
  await browser?.close();
  if (desktop && desktop.exitCode === null) desktop.kill("SIGTERM");
  if (!process.env.ROWSET_E2E_CASSANDRA_PORT) { try { docker("rm", "-fv", name); } catch { /* never started */ } }
  await rm(directory, { recursive: true, force: true });
}
