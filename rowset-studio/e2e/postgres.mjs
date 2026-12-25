/* global process, setTimeout, console, fetch, document, navigator, getComputedStyle, getSelection, localStorage, DataTransfer, ClipboardEvent */
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { createServer } from "node:net";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

const root = resolve(import.meta.dirname, "../..");
const image = JSON.parse(await readFile(join(root, "scripts/audit/images.lock.json"), "utf8")).postgres;
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-postgres-browser-"));
const pgName = `rowset-browser-pg-${process.pid}`;
const password = "RowsetBrowser2026!Pass";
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
async function stopDesktop() {
  if (!desktop || desktop.exitCode !== null) return;
  const exited = new Promise(resolve => desktop.once("exit", resolve));
  desktop.kill("SIGTERM");
  await Promise.race([exited, new Promise(resolve => setTimeout(resolve, 5000))]);
  if (desktop.exitCode === null) desktop.kill("SIGKILL");
}
async function freePort() {
  const server = createServer();
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const port = server.address().port;
  await new Promise(resolve => server.close(resolve));
  return port;
}
try {
  const port = await freePort();
  docker("run", "-d", "--name", pgName, "--memory=512m", "-p", `127.0.0.1:${port}:5432`, "-e", `POSTGRES_PASSWORD=${password}`, "-e", "POSTGRES_DB=rowset_e2e", image);
  await waitFor(() => { docker("exec", pgName, "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "rowset_e2e"); return true; }, "PostgreSQL");
  docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-v", "ON_ERROR_STOP=1", "-c", "CREATE TABLE browser_probe(id integer PRIMARY KEY, label text NOT NULL); INSERT INTO browser_probe VALUES(1,'browser-ok');");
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
  const connection = await request("/api/connections", "POST", { name: "PostgreSQL browser fixture", engine: "postgres", host: "127.0.0.1", port, database: "rowset_e2e", environment: "dev", connectionUsername: "postgres", password, tlsMode: "disable" }, `Bearer ${auth.accessToken}`);
  assert.ok(connection.id);
  const unopened = await request("/api/connections", "POST", { name: "Unopened fixture", engine: "postgres", host: "127.0.0.1", port: 1, database: "unopened", tlsMode: "disable" }, `Bearer ${auth.accessToken}`);
  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage();
  let unopenedMetadataRequests = 0;
  page.on("request", request => { if (request.url().includes(`/connections/${unopened.id}/`) && /\/(schema|databases)(\?|$)/.test(request.url())) unopenedMetadataRequests++; });
  await page.goto(`${base}/connections?desktop=browser-postgres#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: /PostgreSQL browser fixture/ }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  async function run(sql) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.type(sql);
    await page.getByRole("button", { name: /^Run/ }).first().click();
  }
  await run("SELECT id, label FROM browser_probe;");
  try { await page.getByText("browser-ok").waitFor({ timeout: 10000 }); }
  catch (error) { console.log("query diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }
  await page.getByRole("button", { name: "Edit rows" }).click();
  await page.getByTitle("Double-click to edit").filter({ hasText: "browser-ok" }).dblclick();
  await page.locator("td input").fill("browser-edited");
  await page.locator("td input").press("Enter");
  await page.getByRole("button", { name: "Review 1 change" }).click();
  await page.getByRole("button", { name: "Apply 1 statement" }).click();
  await page.getByText("browser-edited").waitFor();
  assert.equal(docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT label FROM browser_probe WHERE id=1"), "browser-edited");

  // Result headers name keys and types, columns fit what they hold, the row
  // numbers have a gutter of their own, a filter waits for Run, and a foreign
  // key value opens the row it points at.
  docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-v", "ON_ERROR_STOP=1", "-c", "CREATE TABLE grid_customer(id integer PRIMARY KEY, name varchar(40)); INSERT INTO grid_customer VALUES (7,'Ada'),(8,'Grace'); CREATE TABLE grid_order(id bigint PRIMARY KEY, customer_id integer REFERENCES grid_customer(id), note text); INSERT INTO grid_order SELECT n, 7 + n % 2, 'note ' || n FROM generate_series(1,40) n; INSERT INTO grid_order VALUES (41, NULL, repeat('long ', 2000));");
  await request(`/api/connections/${connection.id}/schema?database=rowset_e2e&refresh=1`, "GET", undefined, `Bearer ${auth.accessToken}`);
  await page.reload();
  await page.getByTitle("New query tab").waitFor();
  await run("SELECT * FROM grid_order ORDER BY id;");
  const headers = page.locator("thead th");
  await headers.filter({ hasText: "customer_id" }).getByText("FK", { exact: true }).waitFor();
  assert.equal((await headers.nth(1).innerText()).replace(/\s+/g, " ").trim(), "PK id bigint");
  assert.equal(await headers.nth(2).getByTestId("column-type").innerText(), "integer");
  // One line, never cut, and a closed table in every density.
  const settings = page.getByRole("dialog", { name: "Grid settings" });
  const setView = async change => {
    await page.getByRole("button", { name: "View", exact: true }).click();
    const stored = page.waitForResponse(response => response.url().endsWith("/api/grid-settings") && response.request().method() === "PUT");
    await change(settings);
    assert.ok((await stored).ok());
    await page.keyboard.press("Escape");
    await settings.waitFor({ state: "hidden" });
  };
  const setDensity = label => setView(panel => panel.getByRole("button", { name: label, exact: true }).click());
  const setSeparator = on => setView(panel => panel.getByLabel("Thousand separator").setChecked(on));
  await run("SELECT id, name, 'Istanbul'::text AS city, name AS \"WWWWMMMM_wide\" FROM grid_customer ORDER BY id;");
  await page.locator("thead").getByText("city", { exact: true }).waitFor();
  for (const label of ["Compact", "Default", "Roomy"]) {
    await setDensity(label);
    const cut = await page.locator('thead [data-testid="column-name"], thead [data-testid="column-type"]').evaluateAll(items => items.filter(item => item.scrollWidth > item.clientWidth).map(item => item.textContent));
    assert.deepEqual(cut, [], `${label}: headers are cut`);
    const lines = await headers.nth(2).evaluate(th => new Set([...th.querySelectorAll("[data-testid]")].map(item => Math.round((item.getBoundingClientRect().top + item.getBoundingClientRect().bottom) / 4))).size);
    assert.equal(lines, 1, `${label}: the header is one line`);
    assert.equal(await page.locator("table").first().evaluate(table => getComputedStyle(table).borderBottomWidth), "1px");
    if (process.env.HEADER_SHOT) await page.screenshot({ path: process.env.HEADER_SHOT.replace(".png", `-${label}.png`) });
  }
  // No value that fits is cut: "7590 kB" was, a few pixels short.
  const cutCells = () => page.locator("tbody td[data-cell]").evaluateAll(cells => cells.filter(cell => {
    const text = document.createRange(), style = getComputedStyle(cell), edge = cell.getBoundingClientRect();
    text.selectNodeContents(cell);
    return text.getBoundingClientRect().right > edge.right - parseFloat(style.paddingRight) + 0.5;
  }).map(cell => cell.textContent));
  await run("SELECT pg_size_pretty(b) AS s, c, d, n, e, t FROM (VALUES (7816192::bigint, 'WWWWMMMM', date '2026-12-26', 88888888, NULL::text, now()), (8050688, 'iiiiiiii', NULL, 11111111, '', now()), (7772160, 'QQQQGGGG', NULL, 40404040, 'x', now()), (7854080, 'Çağrı Öztürk 🚀', NULL, 1, '@@@@%%%%', now())) v(b, c, d, n, e, t);");
  await page.getByText("7590 kB", { exact: true }).waitFor();
  for (const label of ["Compact", "Default", "Roomy"]) {
    await setDensity(label);
    assert.deepEqual(await cutCells(), [], `${label}: values are cut`);
  }
  await run("SELECT * FROM grid_order ORDER BY id;");
  await headers.filter({ hasText: "customer_id" }).waitFor();
  const box = await page.locator("table").first().boundingBox();
  assert.ok(box.width < 700, `the columns stretched to ${box.width}px`);
  const gutterColor = await page.locator("tbody td").first().evaluate(cell => getComputedStyle(cell).backgroundColor);
  assert.notEqual(gutterColor, await page.locator("tbody td").nth(1).evaluate(cell => getComputedStyle(cell).backgroundColor), "the gutter has its own background");
  const rowCount = () => page.locator("tbody tr:not([aria-hidden])").count();
  await page.getByRole("button", { name: "Filter", exact: true }).click();
  await page.getByLabel("Filter 1 column", { exact: true }).click();
  await page.getByRole("option", { name: "note", exact: true }).click();
  await page.getByLabel("Filter 1 value", { exact: true }).fill("note 13");
  await page.waitForTimeout(500);
  assert.ok(await rowCount() > 20, "typing must not filter");
  await page.getByLabel("Filter 1 value", { exact: true }).press("Enter");
  await page.waitForFunction(() => document.querySelectorAll("tbody tr:not([aria-hidden])").length === 1);
  await page.getByLabel("Filter 1 value", { exact: true }).fill("note 1");
  assert.equal(await rowCount(), 1, "a changed filter waits for Run");
  await page.getByRole("button", { name: "Run filter", exact: true }).click();
  await page.waitForFunction(() => document.querySelectorAll("tbody tr:not([aria-hidden])").length === 11);
  await page.getByRole("button", { name: "Clear filters", exact: true }).click();
  const longCell = page.locator("tbody td").filter({ hasText: "long long" });
  await page.locator("tbody td").nth(1).hover();
  await page.mouse.wheel(0, 5000);
  await longCell.waitFor();
  assert.ok((await longCell.innerText()).length < 400, "a long cell lays out only its start");
  await page.mouse.wheel(0, -5000);
  await page.locator("tbody tr").first().getByText("note 1", { exact: true }).waitFor();
  if (process.env.GRID_SHOT) {
    await page.locator("tbody tr").nth(3).hover();
    await page.screenshot({ path: process.env.GRID_SHOT });
    await page.evaluate(() => document.documentElement.classList.add("dark"));
    await page.waitForTimeout(300);
    await page.screenshot({ path: process.env.GRID_SHOT.replace(".png", "-dark.png") });
    await page.evaluate(() => document.documentElement.classList.remove("dark"));
  }
  await page.locator("tbody tr").first().getByRole("button", { name: "8", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "grid_customer" }).waitFor();
  await page.getByText("Grace", { exact: true }).waitFor();
  assert.equal(await rowCount(), 1);

  // Values are shown for reading; what is copied is the value itself.
  await run(`SELECT NULL::text AS nothing, ''::text AS blank, 1234567.50::numeric AS amount, true AS yes, false AS no, timestamptz '2020-01-02 03:04:05+00' AS moment, '{"user":{"id":12345678901234567890,"tags":["a","b"]}}'::jsonb AS doc;`);
  const cell = index => page.locator("tbody tr").first().locator("td").nth(index);
  await page.locator("thead").getByText("nothing", { exact: true }).waitFor();
  await cell(1).getByText("NULL", { exact: true }).waitFor();
  assert.equal(await cell(2).innerText(), "empty");
  assert.equal(await cell(3).evaluate(td => getComputedStyle(td).textAlign), "right");
  await cell(4).getByRole("img", { name: "true" }).waitFor();
  await cell(5).getByRole("img", { name: "false" }).waitFor();
  assert.match(await cell(6).innerText(), /^2020-01-0\d \d\d:\d\d:05[+-]\d\d:\d\d$/);
  assert.match(await cell(6).getAttribute("title"), /Time zone UTC.*years ago/);
  await setSeparator(true);
  await cell(3).getByTestId("grouped-number").waitFor();
  assert.equal(await cell(3).innerText(), "1234567.50", "the gaps are not characters");
  const copied = (first, last) => page.evaluate(([first, last]) => {
    const cells = document.querySelectorAll("tbody td[data-cell]");
    const range = document.createRange();
    range.setStart(cells[first], 0);
    range.setEnd(cells[last], cells[last].childNodes.length);
    getSelection().removeAllRanges();
    getSelection().addRange(range);
    const data = new DataTransfer();
    cells[first].dispatchEvent(new ClipboardEvent("copy", { bubbles: true, cancelable: true, clipboardData: data }));
    getSelection().removeAllRanges();
    return data.getData("text/plain");
  }, [first, last]);
  assert.equal(await copied(3, 3), "true");
  assert.equal(await copied(0, 4), "NULL\t\t1234567.50\ttrue\tfalse");
  if (process.env.VALUES_SHOT) await page.screenshot({ path: process.env.VALUES_SHOT });
  await cell(7).getByRole("button").click();
  const cellDialog = page.getByRole("dialog", { name: "Cell doc" });
  await cellDialog.getByRole("tree").getByText("12345678901234567890", { exact: true }).waitFor();
  if (process.env.TREE_SHOT) await page.screenshot({ path: process.env.TREE_SHOT });
  await cellDialog.getByRole("button", { name: "Text", exact: true }).click();
  assert.match(await cellDialog.getByLabel("Value").inputValue(), /12345678901234567890/);
  await page.keyboard.press("Escape");
  await cellDialog.waitFor({ state: "hidden" });
  await setSeparator(false);

  // The View settings live in Rowset's store: a browser that forgot
  // everything shows them again.
  await setDensity("Compact");
  await setSeparator(true);
  await page.evaluate(() => { for (const key of Object.keys(localStorage)) if (key.startsWith("rowset.editor.grid")) localStorage.removeItem(key); });
  await page.reload();
  await page.getByTitle("New query tab").waitFor();
  await run("SELECT 1234567 AS stored_view;");
  await cell(1).getByTestId("grouped-number").waitFor();
  await page.getByRole("button", { name: "View", exact: true }).click();
  assert.equal(await settings.getByRole("button", { name: "Compact" }).getAttribute("aria-pressed"), "true");
  assert.ok(await settings.getByLabel("Thousand separator").isChecked());
  for (const scheme of process.env.VIEW_SHOT ? ["light", "dark"] : []) {
    await page.evaluate(dark => document.documentElement.classList.toggle("dark", dark), scheme === "dark");
    await page.screenshot({ path: process.env.VIEW_SHOT.replace(".png", `-${scheme}.png`) });
  }
  await page.keyboard.press("Escape");

  await run("SELECT pg_sleep(10);");
  await page.getByRole("button", { name: "Stop", exact: true }).click({ force: true });
  await page.getByRole("button", { name: "Stop", exact: true }).waitFor({ state: "hidden" });
  await run("SELECT label FROM browser_probe;");
  await page.getByText("browser-edited").waitFor();

  const tabCount = await page.getByTitle("Close tab").count();
  await page.getByTitle("New query tab").click();
  await page.waitForFunction(count => document.querySelectorAll('[title="Close tab"]').length === count + 1, tabCount);
  await run("SELECT pg_sleep(10);");
  await page.getByRole("button", { name: "Stop", exact: true }).waitFor();
  page.once("dialog", dialog => void dialog.accept());
  await page.getByTitle("Close tab").last().click();
  await page.waitForFunction(count => document.querySelectorAll('[title="Close tab"]').length === count, tabCount);

  docker("stop", pgName);
  await run("SELECT label FROM browser_probe;");
  await page.getByText("Failed", { exact: true }).waitFor();
  docker("start", pgName);
  await waitFor(() => { docker("exec", pgName, "pg_isready", "-h", "127.0.0.1", "-U", "postgres", "-d", "rowset_e2e"); return true; }, "restarted PostgreSQL");
  await run("SELECT label FROM browser_probe;");
  try { await page.getByText("browser-edited").waitFor({ timeout: 8000 }); }
  catch (error) { console.log("reconnect diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }

  // Server diagnostics open in a tab of their own and run like any query.
  await page.getByRole("button", { name: "Snippets", exact: true }).click();
  await page.getByRole("menuitem", { name: "Largest tables", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "pg_total_relation_size" }).waitFor();
  const diagnostics = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  assert.ok((await diagnostics).ok());
  await page.getByText("index_size", { exact: true }).first().waitFor();
  // Copy as Markdown takes the rows shown, ready for a ticket.
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"], { origin: base });
  await page.getByRole("button", { name: "Copy", exact: true }).click();
  await page.getByRole("menuitem", { name: "Copy as Markdown table", exact: true }).click();
  await page.getByRole("button", { name: /^Copied \d+ rows?$/ }).waitFor();
  const markdown = await page.evaluate(() => navigator.clipboard.readText());
  assert.match(markdown, /^\| schema_name \| table_name \| estimated_rows \| total_size \| data_size \| index_size \|\n(\| --- ){6}\|\n\| public \| browser_probe \| /m);

  // Management uses the same metadata and query path as the editor.
  docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-v", "ON_ERROR_STOP=1", "-c", "CREATE INDEX browser_probe_idx ON browser_probe(label DESC) INCLUDE(id) WHERE label IS NOT NULL;");
  async function tableMenu(connectionName) {
    const branch = page.getByRole("button", { name: `${connectionName} actions`, exact: true }).locator("..").locator("..");
    await branch.getByRole("button", { name: "rowset_e2e actions", exact: true }).waitFor();
    const databaseRow = branch.getByRole("button", { name: "rowset_e2e actions", exact: true }).locator("..");
    const expand = databaseRow.getByRole("button", { name: "Expand", exact: true });
    if (await expand.count()) await expand.click();
    if (!await branch.getByRole("button", { name: "public.browser_probe", exact: true }).count()) await branch.getByRole("button", { name: /^Tables/ }).click();
    await branch.getByRole("button", { name: "public.browser_probe", exact: true }).hover();
    await branch.getByRole("button", { name: "More actions for public.browser_probe", exact: true }).click();
  }
  async function inspectTable(connectionName) {
    await tableMenu(connectionName);
    await page.getByRole("menuitem", { name: "Inspect structure…", exact: true }).click();
    return page.getByRole("dialog");
  }
  // The maintenance script opens in its own tab; its VACUUM runs outside a
  // transaction like any statement with Auto-commit on.
  await tableMenu("PostgreSQL browser fixture");
  await page.getByRole("menuitem", { name: "Maintenance script", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "VACUUM (ANALYZE, VERBOSE)" }).waitFor();
  const vacuum = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  assert.ok((await vacuum).ok());
  await waitFor(() => docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT last_vacuum IS NOT NULL AND last_analyze IS NOT NULL FROM pg_stat_user_tables WHERE relname='browser_probe'") === "t", "VACUUM ANALYZE");
  // Table statistics (pgAdmin's Statistics tab): two SELECTs, two results;
  // the last one, each index with its scans and size, is shown.
  await tableMenu("PostgreSQL browser fixture");
  await page.getByRole("menuitem", { name: "Table statistics", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "pg_stat_user_tables" }).waitFor();
  await page.getByTitle("Run all, files and workspace").click();
  await page.getByRole("menuitem", { name: /Run all statements/ }).click();
  await page.getByText("browser_probe_pkey").first().waitFor();
  await page.getByText(/^entries_read$/).first().waitFor();
  let inspector = await inspectTable("PostgreSQL browser fixture");
  await inspector.getByRole("tab", { name: /Indexes/ }).click();
  await inspector.getByRole("button", { name: "Refresh metadata", exact: true }).click();
  await inspector.getByText("browser_probe_idx", { exact: true }).waitFor();
  await inspector.getByText("(label DESC)", { exact: true }).waitFor();
  await inspector.getByText("INCLUDE (id)", { exact: true }).waitFor();
  await inspector.getByText(/WHERE.*label IS NOT NULL/).waitFor();
  const primary = inspector.getByRole("heading", { name: "browser_probe_pkey", exact: true }).locator("..").locator("..");
  assert.equal(await primary.getByRole("button", { name: "Preview DROP INDEX SQL…", exact: true }).count(), 0);
  await inspector.getByRole("button", { name: "Create index SQL…", exact: true }).click();
  await inspector.getByLabel("Index name", { exact: true }).fill("browser_created_idx");
  await inspector.getByRole("checkbox", { name: "label", exact: true }).check();
  let submitted = 0;
  page.on("request", request => { if (request.method() === "POST" && request.url().endsWith("/query")) submitted++; });
  await inspector.getByRole("button", { name: "Open script in editor", exact: true }).click();
  await inspector.waitFor({ state: "hidden" });
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "browser_created_idx" }).waitFor();
  assert.equal(submitted, 0, "an index preview must not run a query");
  const finished = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  await (await finished).finished();
  await waitFor(() => docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT count(*) FROM pg_indexes WHERE indexname='browser_created_idx'") === "1", "created index");
  inspector = await inspectTable("PostgreSQL browser fixture");
  await inspector.getByRole("tab", { name: /Indexes/ }).click();
  await inspector.getByRole("button", { name: "Refresh metadata", exact: true }).click();
  await inspector.getByRole("heading", { name: "browser_created_idx", exact: true }).waitFor();
  const createdIndex = inspector.getByRole("heading", { name: "browser_created_idx", exact: true }).locator("..").locator("..");
  await createdIndex.getByRole("button", { name: "Preview DROP INDEX SQL…", exact: true }).click();
  await inspector.getByRole("button", { name: "Open script in editor", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "DROP" }).waitFor();
  assert.equal(submitted, 1, "DROP preview must not execute SQL");
  // Table/column forms prepare drafts and use the ordinary governed Run path.
  const dbActions = page.getByRole("button", { name: "PostgreSQL browser fixture actions", exact: true }).locator("..").locator("..").getByRole("button", { name: "rowset_e2e actions", exact: true });
  await dbActions.click();
  await page.getByRole("menuitem", { name: "Create table SQL…", exact: true }).click();
  let form = page.getByRole("dialog", { name: "Create table", exact: true });
  await form.getByRole("textbox", { name: "Table name", exact: true }).fill("browser_managed");
  await form.getByRole("textbox", { name: "Column 1 name", exact: true }).fill("id");
  await form.getByRole("textbox", { name: "Column 1 type expression", exact: true }).fill("INTEGER");
  await form.getByRole("checkbox", { name: "Primary key", exact: true }).check();
  await form.getByRole("button", { name: "Add another column", exact: true }).click();
  await form.getByRole("textbox", { name: "Column 2 name", exact: true }).fill("name");
  await form.getByRole("textbox", { name: "Column 2 default", exact: true }).fill("'İstanbul'");
  await form.getByRole("button", { name: "Open script in editor", exact: true }).click();
  await form.waitFor({ state: "hidden" });
  assert.equal(submitted, 1, "table creation preview executed a query");
  let ddlFinished = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  assert.ok((await ddlFinished).ok());
  await waitFor(() => docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT count(*) FROM information_schema.tables WHERE table_name='browser_managed'") === "1", "created table");
  inspector = await inspectTable("PostgreSQL browser fixture");
  await inspector.getByRole("button", { name: "Add column SQL…", exact: true }).click();
  form = page.getByRole("dialog", { name: "Add column", exact: true });
  await form.getByRole("textbox", { name: "Column 1 name", exact: true }).fill("memo");
  await form.getByRole("textbox", { name: "Column 1 default", exact: true }).fill("1; DROP TABLE browser_probe");
  await form.getByRole("alert").waitFor();
  assert.equal(await form.getByRole("button", { name: "Open script in editor", exact: true }).isEnabled(), false);
  await form.getByRole("textbox", { name: "Column 1 default", exact: true }).fill("'new'");
  await form.getByRole("button", { name: "Open script in editor", exact: true }).click();
  await page.getByRole("dialog").waitFor({ state: "hidden" });
  assert.equal(submitted, 2, "column preview executed a query");
  ddlFinished = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  assert.ok((await ddlFinished).ok());
  await waitFor(() => docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT count(*) FROM information_schema.columns WHERE table_name='browser_probe' AND column_name='memo'") === "1", "added column");
  inspector = await inspectTable("PostgreSQL browser fixture");
  await inspector.getByRole("button", { name: "Refresh metadata", exact: true }).click();
  await inspector.getByRole("button", { name: "Rename memo…", exact: true }).click();
  form = page.getByRole("dialog", { name: "Rename column", exact: true });
  await form.getByRole("textbox", { name: "New name", exact: true }).fill("note");
  await form.getByRole("button", { name: "Open script in editor", exact: true }).click();
  await page.getByRole("dialog").waitFor({ state: "hidden" });
  assert.equal(submitted, 3, "rename preview executed a query");
  ddlFinished = page.waitForResponse(response => response.request().method() === "POST" && response.url().endsWith("/query"));
  await page.getByRole("button", { name: /^Run/ }).first().click();
  assert.ok((await ddlFinished).ok());
  await waitFor(() => docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT count(*) FROM information_schema.columns WHERE table_name='browser_probe' AND column_name='note'") === "1", "renamed column");
  const readOnly = await request("/api/connections", "POST", { name: "PostgreSQL readonly fixture", engine: "postgres", host: "127.0.0.1", port, database: "rowset_e2e", connectionUsername: "postgres", password, tlsMode: "disable", readOnly: true }, `Bearer ${auth.accessToken}`);
  assert.ok(readOnly.id);
  await page.getByText("Tabs auto-saved", { exact: true }).waitFor();
  await page.goto(`${base}/connections`);
  await page.getByRole("row", { name: /PostgreSQL readonly fixture/ }).getByRole("button", { name: "Open", exact: true }).click();
  inspector = await inspectTable("PostgreSQL readonly fixture");
  assert.equal(await inspector.getByRole("button", { name: "Add column SQL…", exact: true }).count(), 0);
  assert.equal(await inspector.getByRole("button", { name: "Rename table SQL…", exact: true }).count(), 0);
  await inspector.getByRole("tab", { name: /Indexes/ }).click();
  assert.equal(await inspector.getByRole("button", { name: "Create index SQL…", exact: true }).count(), 0);
  assert.equal(await inspector.getByRole("button", { name: "Preview DROP INDEX SQL…", exact: true }).count(), 0);
  await page.keyboard.press("Escape");
  const readonlyBranch = page.getByRole("button", { name: "PostgreSQL readonly fixture actions", exact: true }).locator("..").locator("..");
  await readonlyBranch.getByRole("button", { name: "rowset_e2e actions", exact: true }).locator("..").getByRole("button", { name: "Collapse", exact: true }).click();
  const search = page.getByRole("textbox", { name: "Search databases, tables and columns", exact: true });
  await search.fill("browser_probe_idx");
  await readonlyBranch.getByRole("button", { name: "public.browser_probe", exact: true }).waitFor();
  await search.press("Escape");
  assert.equal(await readonlyBranch.getByRole("button", { name: "public.browser_probe", exact: true }).count(), 0, "clearing search should restore the collapsed database");
  assert.equal(unopenedMetadataRequests, 0, "the explorer connected to an unopened saved connection");
  // Closing the window with a manual transaction open rolls it back at once
  // instead of leaving its locks until the idle timeout.
  const closingTicket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  const closing = await browser.newPage();
  await closing.goto(`${base}/connections?desktop=browser-postgres-close#local=${closingTicket.ticket}`);
  await closing.getByRole("row", { name: /PostgreSQL browser fixture/ }).getByRole("button", { name: "Open", exact: true }).click();
  await closing.getByTitle("New query tab").waitFor();
  await closing.getByRole("switch", { name: "Manual commit" }).click();
  await closing.locator(".monaco-editor .view-lines").first().click();
  await closing.keyboard.press("ControlOrMeta+A");
  await closing.keyboard.insertText("UPDATE browser_probe SET id = id WHERE id = 1");
  await closing.getByRole("button", { name: /^Run/ }).first().click();
  await closing.getByRole("button", { name: "Rollback", exact: true }).waitFor();
  const openTransactions = () => docker("exec", pgName, "psql", "-U", "postgres", "-d", "rowset_e2e", "-tAc", "SELECT count(*) FROM pg_stat_activity WHERE state LIKE 'idle in transaction%'");
  await waitFor(() => openTransactions() === "1", "an open transaction");
  await closing.close({ runBeforeUnload: false });
  await waitFor(() => openTransactions() === "0", "rollback after the window closed", 40);
  console.log("PostgreSQL browser E2E passed: grid edit, headers, filter and foreign-key links, cancel/recover, reconnect, copy as Markdown, maintenance VACUUM, table statistics, index and table/column SQL drafts, read-only controls, collapsed-tree search, no unopened connections and rollback when the window closes");
} finally {
  await browser?.close();
  await stopDesktop();
  try { docker("rm", "-fv", pgName); } catch { /* never started */ }
  await rm(directory, { recursive: true, force: true });
}
