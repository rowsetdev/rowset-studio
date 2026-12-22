/* global process, setTimeout, console, fetch */
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { createServer } from "node:net";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

// MongoDB in Studio: a find typed in the editor and its Explain Plan, the collection's Schema tab
// (sampled fields and types) and Export Collection from the schema browser. ROWSET_E2E_MONGODB_PORT reuses a running server on 127.0.0.1.
const root = resolve(import.meta.dirname, "../..");
const image = JSON.parse(await readFile(join(root, "scripts/audit/images.lock.json"), "utf8")).mongodb;
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-mongodb-browser-"));
const name = `rowset-browser-mongodb-${process.pid}`;
const reuse = process.env.ROWSET_E2E_MONGODB_PORT;
const database = `rowset_e2e_${process.pid}`;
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
let api;
let connectionId;
try {
  const port = reuse ? Number(reuse) : await freePort();
  if (!reuse) {
    docker("run", "-d", "--name", name, "--memory=512m", "-p", `127.0.0.1:${port}:27017`, image);
    await waitFor(() => docker("exec", name, "mongosh", "--quiet", "--eval", "db.runCommand({ping:1}).ok") === "1", "MongoDB");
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
  api = (path, method, body) => request(path, method, body, `Bearer ${auth.accessToken}`);
  const connection = await api("/api/connections", "POST", { name: "MongoDB browser fixture", engine: "mongodb", host: "127.0.0.1", port, database, environment: "dev", tlsMode: "disable" });
  connectionId = connection.id;
  await api(`/api/connections/${connectionId}/documents/insertMany`, "POST", { collection: "orders", documents: [{ _id: 1, item: "tea", qty: 2 }, { _id: 2, item: "kahve", qty: 1, notes: { gift: true } }] });
  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage({ acceptDownloads: true });
  await page.goto(`${base}/connections?desktop=browser-mongodb#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: /MongoDB browser fixture/ }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  async function run(command) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.press("Backspace");
    await page.keyboard.type(command);
    await page.getByRole("button", { name: /^Run/ }).first().click();
  }
  await run('db.orders.find({ "item": "kahve" })');
  try { await page.getByText("1 rows").first().waitFor({ timeout: 10000 }); }
  catch (error) { console.log("diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }

  // Explain Plan: the same find, drawn in the Plan tab with its findings.
  await page.getByRole("button", { name: "Explain", exact: true }).click();
  try { await page.locator(".ef").getByText("Collection scan").first().waitFor({ timeout: 10000 }); }
  catch (error) { console.log("diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }
  assert.match(await page.locator(".ef").innerText(), /COLLSCAN/);

  const branch = page.getByRole("button", { name: "MongoDB browser fixture actions", exact: true }).locator("..").locator("..");
  const databaseRow = branch.getByRole("button", { name: `${database} actions`, exact: true }).locator("..");
  await databaseRow.waitFor();
  const expand = databaseRow.getByRole("button", { name: "Expand", exact: true });
  if (await expand.count()) await expand.click();
  const collection = branch.getByRole("button", { name: `${database}.orders`, exact: true });
  if (!await collection.count()) await branch.getByRole("button", { name: /^Collections/ }).click();
  const menu = async () => {
    await collection.hover();
    await branch.getByRole("button", { name: `More actions for ${database}.orders`, exact: true }).click();
  };
  await menu();
  await page.getByRole("menuitem", { name: "Inspect structure…", exact: true }).click();
  await page.getByText("Fields of 2 randomly sampled documents.").waitFor();
  const schemaRows = await page.locator("tbody tr").allInnerTexts();
  assert.deepEqual(schemaRows.map(row => row.replace(/\s+/g, " ").trim()), ["_id Int32 100%", "item String 100%", "qty Int32 100%", "notes Document 50%", "notes.gift Boolean 50%"]);
  // Indexes tab: each index with its usage since restart and size (Compass).
  await page.getByRole("tab", { name: "Indexes (1)" }).click();
  await page.getByText(/^(Never used|Used [\d,]+ times?) since \d+ \w+ \d{4} · \d+ KB$/).waitFor();
  await page.keyboard.press("Escape");
  await menu();
  const [download] = await Promise.all([page.waitForEvent("download"), page.getByRole("menuitem", { name: "Export as CSV", exact: true }).click()]);
  const csv = await readFile(await download.path(), "utf8");
  assert.equal(csv, '\ufeff_id,item,qty,notes\n1,tea,2,\n2,kahve,1,"{""gift"":true}"\n');

  // The shell's other methods: insertOne, then countDocuments, distinct and
  // findOne, which run as aggregate/find.
  await page.keyboard.press("Escape");
  await run('db.orders.insertOne({ "_id": 3, "item": "simit", "qty": 4 })');
  await waitFor(async () => (await api(`/api/connections/${connectionId}/documents/find`, "POST", { collection: "orders", filter: { _id: 3 } })).documents.length === 1, "insertOne from the editor");
  await run('db.orders.countDocuments({ "qty": { "$gt": 1 } })');
  await page.getByText(/"count":/).first().waitFor();
  await run('db.orders.distinct("item")');
  await page.getByText(/"values":/).first().waitFor();
  await page.getByText(/"simit"/).first().waitFor();
  await run('db.orders.findOne({ "item": "simit" })');
  await page.getByText("1 rows").first().waitFor();
  await run("db.orders.mapReduce(1, 2)");
  await page.getByText(/mapReduce\(\) is not run by the editor/).first().waitFor();

  console.log("MongoDB browser E2E passed: editor find, Explain Plan, Schema and Indexes tabs, Export Collection as CSV, insertOne, countDocuments, distinct, findOne");
} finally {
  await browser?.close();
  if (reuse && api && connectionId) {
    try { await api(`/api/connections/${connectionId}/documents/ddl`, "POST", { collection: "orders", operation: "drop" }); } catch { /* deny_drop may refuse; the database is the run's own */ }
  }
  if (desktop && desktop.exitCode === null) desktop.kill("SIGTERM");
  if (!reuse) { try { docker("rm", "-fv", name); } catch { /* never started */ } }
  await rm(directory, { recursive: true, force: true });
}
