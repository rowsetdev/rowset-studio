/* global process, setTimeout, console, fetch */
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { createServer } from "node:net";
import { URL } from "node:url";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

const root = resolve(import.meta.dirname, "../..");
const image = JSON.parse(await readFile(join(root, "scripts/audit/images.lock.json"), "utf8")).mysql;
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-mysql-browser-"));
const name = `rowset-browser-mysql-${process.pid}`;
const password = "RowsetBrowserFixture2026";
let desktop, browser;
function docker(...args) { return execFileSync("docker", args, { encoding: "utf8", timeout: 30000, stdio: ["ignore", "pipe", "pipe"] }).trim(); }
async function waitFor(predicate, label) {
  for (let attempt = 0; attempt < 180; attempt++) {
    try { const value = await predicate(); if (value) return value; } catch { /* starting */ }
    await new Promise(resolve => setTimeout(resolve, 250));
  }
  throw new Error(`${label} did not become ready`);
}
try {
  const server = createServer();
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const port = server.address().port;
  await new Promise(resolve => server.close(resolve));
  docker("run", "-d", "--name", name, "--memory=640m", "-p", `127.0.0.1:${port}:3306`, "-e", `MYSQL_ROOT_PASSWORD=${password}`, "-e", "MYSQL_ROOT_HOST=%", "-e", "MYSQL_DATABASE=rowset_e2e", image);
  await waitFor(() => { docker("exec", "-e", `MYSQL_PWD=${password}`, name, "mysqladmin", "-h127.0.0.1", "-uroot", "ping"); return true; }, "MySQL");
  docker("exec", "-e", `MYSQL_PWD=${password}`, name, "mysql", "-uroot", "-e", "CREATE TABLE rowset_e2e.orders(id int PRIMARY KEY,status varchar(100)); CREATE INDEX orders_status_idx ON rowset_e2e.orders(status(12) DESC); CREATE DATABASE rowset_other; CREATE TABLE rowset_other.other_orders(id int PRIMARY KEY); CREATE DATABASE never_opened;");
  desktop = spawn(binary, ["desktop"], { env: { ...process.env, ROWSET_DESKTOP_DIR: directory, ROWSET_SECRET_STORE: "file", ROWSET_DESKTOP_NO_BROWSER: "1", ROWSET_DETACHED: "1" }, stdio: "ignore" });
  const state = await waitFor(async () => JSON.parse(await readFile(join(directory, "instance.json"), "utf8")), "Core");
  const base = `http://127.0.0.1:${state.port}`;
  async function request(path, body, token) {
    const response = await fetch(base + "/api" + path, { method: body === undefined ? "GET" : "POST", headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` }, body: body === undefined ? undefined : JSON.stringify(body) });
    const data = await response.json(); assert.ok(response.ok && !data.error, `${path}: ${JSON.stringify(data)}`); return data;
  }
  const ticket = await request("/local/open", {}, state.key);
  const token = (await request("/auth/local", ticket, "")).accessToken;
  const connection = await request("/connections", { name: "MySQL browser fixture", engine: "mysql", host: "127.0.0.1", port, database: "rowset_e2e", connectionUsername: "root", password, tlsMode: "disable" }, token);
  const opened = await request("/local/open", {}, state.key);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage();
  const errors = [], otherSchemas = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("request", request => {
    const url = new URL(request.url());
    if (url.pathname === `/api/connections/${connection.id}/schema` && url.searchParams.get("database") !== "rowset_e2e") otherSchemas.push(url.searchParams.get("database"));
  });
  await page.goto(`${base}/connections#local=${opened.ticket}`);
  await page.getByRole("row", { name: /MySQL browser fixture/ }).getByRole("button", { name: "Open", exact: true }).click();
  await page.getByRole("button", { name: "rowset_e2e actions", exact: true }).waitFor();
  await page.getByRole("button", { name: "rowset_e2e actions", exact: true }).locator("..").getByRole("button", { name: "Expand", exact: true }).click();
  await page.getByRole("button", { name: /^Tables/ }).click();
  await page.getByRole("button", { name: "orders", exact: true }).hover();
  await page.getByRole("button", { name: "More actions for orders", exact: true }).click();
  await page.getByRole("menuitem", { name: "Inspect structure…", exact: true }).click();
  const inspector = page.getByRole("dialog");
  await inspector.getByRole("tab", { name: /Indexes/ }).click();
  await inspector.getByText("(status(12) DESC)", { exact: true }).waitFor();
  assert.deepEqual(otherSchemas, [], "opening one database introspected unrelated databases");
  await page.keyboard.press("Escape");
  // Table maintenance opens as a script in its own tab; ANALYZE TABLE runs.
  await page.getByRole("button", { name: "orders", exact: true }).hover();
  await page.getByRole("button", { name: "More actions for orders", exact: true }).click();
  await page.getByRole("menuitem", { name: "Maintenance script", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "ANALYZE TABLE" }).waitFor();
  const analyzed = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  assert.ok((await analyzed).ok());
  await page.getByText("Msg_text", { exact: true }).first().waitFor();
  const editor = page.locator(".monaco-editor .view-lines").first();
  await editor.click(); await page.keyboard.press("ControlOrMeta+A");
  const loaded = page.waitForResponse(response => response.url().includes(`/connections/${connection.id}/schema?`) && new URL(response.url()).searchParams.get("database") === "rowset_other");
  await page.keyboard.type("SELECT * FROM `rowset_other`.");
  await (await loaded).finished();
  await page.locator(".suggest-widget.visible").getByText("other_orders", { exact: true }).first().waitFor();
  await page.keyboard.press("Escape");
  const search = page.getByRole("textbox", { name: "Search databases, tables and columns", exact: true });
  await search.fill("other_orders");
  await page.getByRole("button", { name: "other_orders", exact: true }).waitFor();
  assert.deepEqual(otherSchemas, ["rowset_other"], "completion or search fetched unrelated schemas");
  assert.deepEqual(errors, []);
  // Execute engine-specific scripts against a disposable MySQL database.
  async function generated(input) {
    return (await request(`/connections/${connection.id}/schema/script`, input, token)).sql;
  }
  const scripts = [
    { operation: "create-table", schema: "rowset_e2e", table: "managed", columns: [{ name: "id", type: "INTEGER", primary: true }, { name: "name", type: "TEXT", nullable: true, default: "'İstanbul'" }] },
    { operation: "add-column", schema: "rowset_e2e", table: "managed", columns: [{ name: "active", type: "BOOLEAN", nullable: false, default: "TRUE" }] },
    { operation: "rename-column", schema: "rowset_e2e", table: "managed", name: "name", newName: "display name" },
    { operation: "rename-table", schema: "rowset_e2e", table: "managed", newName: "renamed" },
  ];
  for (const input of scripts) {
    const sql = await generated(input);
    await request(`/connections/${connection.id}/query`, { sql, database: "rowset_e2e", maxRows: 100 }, token);
  }
  docker("exec", "-e", `MYSQL_PWD=${password}`, name, "mysql", "-uroot", "-e", "INSERT INTO rowset_e2e.renamed(id) VALUES(1);");
  const data = await request(`/connections/${connection.id}/query`, { sql: "SELECT `display name`, active FROM renamed WHERE id=1", database: "rowset_e2e", maxRows: 100 }, token);
  assert.equal(data.rows[0][0], "İstanbul");
  assert.equal(Number(data.rows[0][1]), 1);
  for (const input of [{ operation: "drop-column", schema: "rowset_e2e", table: "renamed", name: "active" }, { operation: "drop-table", schema: "rowset_e2e", table: "renamed" }]) {
    const sql = await generated(input);
    const response = await fetch(`${base}/api/connections/${connection.id}/query`, { method: "POST", headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` }, body: JSON.stringify({ sql, database: "rowset_e2e" }) });
    assert.equal(response.status, 403, "DROP scripts must obey existing policies");
    // Check actual syntax separately within this disposable fixture.
    docker("exec", "-e", `MYSQL_PWD=${password}`, name, "mysql", "-uroot", "-e", sql);
  }
  console.log("MySQL browser E2E passed: prefix/DESC index metadata, ANALYZE TABLE maintenance script, lazy cross-database completion, cached-object search, no unrelated introspection, table/column lifecycle and governed DROP");
} finally {
  await browser?.close();
  if (desktop && desktop.exitCode === null) {
    const exited = new Promise(resolve => desktop.once("exit", resolve));
    desktop.kill("SIGTERM");
    await Promise.race([exited, new Promise(resolve => setTimeout(resolve, 5000))]);
    if (desktop.exitCode === null) desktop.kill("SIGKILL");
  }
  try { docker("rm", "-fv", name); } catch { /* never started */ }
  await rm(directory, { recursive: true, force: true });
}
