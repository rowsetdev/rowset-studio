/* global process, Buffer, setTimeout, console, fetch, document */
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { resolve, join } from "node:path";
import { chromium } from "playwright-core";

const root = resolve(import.meta.dirname, "../..");
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-browser-e2e-"));
const database = join(directory, "browser.sqlite");
execFileSync("sqlite3", [database, "CREATE TABLE probe(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO probe VALUES(1,'browser-ok');"]);
const child = spawn(binary, ["desktop"], { env: { ...process.env, ROWSET_DESKTOP_DIR: directory, ROWSET_DESKTOP_NO_BROWSER: "1", ROWSET_DETACHED: "1" }, stdio: "ignore" });
let browser;
let keychainID;
try {
  let state;
  for (let attempt = 0; attempt < 150; attempt++) {
    try { state = JSON.parse(await readFile(join(directory, "instance.json"), "utf8")); break; }
    catch { await new Promise(resolve => setTimeout(resolve, 100)); }
  }
  assert.ok(state?.port && state?.key, "desktop did not start");
  console.log("desktop ready");
  // A new installation keeps its keys in the system keychain, never in the
  // data directory (Linux without a secret service keeps them in the file).
  const envFile = await readFile(join(directory, "rowset-community.env"), "utf8");
  keychainID = /^ROWSET_KEYCHAIN_ID=(\w+)$/m.exec(envFile)?.[1];
  if (process.platform === "darwin") {
    assert.ok(keychainID && !/ROWSET_ENC_KEY|ROWSET_JWT_SECRET/.test(envFile), "the keys must be in the keychain, not rowset-community.env");
    const raw = execFileSync("security", ["find-generic-password", "-s", "Rowset", "-a", `desktop-${keychainID}`, "-w"], { encoding: "utf8" }).trim();
    const stored = raw.startsWith("go-keyring-base64:") ? Buffer.from(raw.slice(18), "base64").toString("utf8") : raw;
    assert.ok(stored.includes("ROWSET_ENC_KEY"), "keychain entry has no encryption key");
    console.log("keys in the keychain");
  }
  const base = `http://127.0.0.1:${state.port}`;
  async function request(path, method = "GET", body, authorization) {
    const response = await fetch(base + path, { method, headers: { ...(body ? { "content-type": "application/json" } : {}), ...(authorization ? { authorization } : {}) }, body: body ? JSON.stringify(body) : undefined });
    const value = await response.json();
    assert.ok(response.ok, `${method} ${path}: ${JSON.stringify(value)}`);
    return value;
  }
  const opened = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  const auth = await request("/api/auth/local", "POST", { ticket: opened.ticket });
  const connection = await request("/api/connections", "POST", { name: "Browser fixture", engine: "sqlite", host: "localhost", port: 1, database, environment: "dev", connectionUsername: "local", password: "local" }, `Bearer ${auth.accessToken}`);
  console.log("fixture created");
  assert.ok(connection.id, "fixture connection was not created");
  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage();
  await page.goto(`${base}/connections?desktop=browser-e2e#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: /Browser fixture/ }).getByRole("button", { name: "Duplicate" }).click();
  const copy = page.getByRole("dialog", { name: "Duplicate connection" });
  assert.equal(await copy.getByLabel("Name", { exact: true }).inputValue(), "Browser fixture copy");
  await copy.getByRole("button", { name: "Test connection" }).click();
  await copy.getByText(/^Connected in/).waitFor();
  await copy.getByRole("button", { name: "Create" }).click();
  const copied = page.getByRole("row", { name: /Browser fixture copy/ });
  await copied.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Delete connection" }).click();
  await copied.waitFor({ state: "hidden" });
  await page.getByRole("button", { name: "New connection" }).click();
  await page.getByPlaceholder("postgresql://user:password@host/database").fill("mongodb+srv://app:secret@cluster0.abcde.mongodb.net/shop?retryWrites=true&w=majority");
  await page.getByRole("button", { name: "Use URL" }).click();
  assert.equal(await page.getByPlaceholder("host", { exact: true }).inputValue(), "mongodb+srv://cluster0.abcde.mongodb.net");
  await page.getByRole("dialog").getByRole("button", { name: "Cancel" }).click();
  console.log("connection duplicated");
  await page.getByRole("row", { name: /Browser fixture/ }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  // Connections are added, edited, duplicated and deleted without leaving the editor.
  assert.equal(await page.getByRole("region", { name: "Connections" }).count(), 0, "the tree is the only list of connections");
  await page.getByRole("button", { name: "Add a connection" }).click();
  await page.getByRole("dialog", { name: "New connection" }).getByRole("button", { name: "Cancel" }).click();
  const menu = async (name, item) => {
    await page.getByRole("button", { name: `${name} actions`, exact: true }).click();
    await page.getByRole("menuitem", { name: item, exact: true }).click();
  };
  await menu("Browser fixture", "Duplicate connection");
  await page.getByRole("dialog", { name: "Duplicate connection" }).getByRole("button", { name: "Create" }).click();
  await menu("Browser fixture copy", "Edit connection");
  const editor = page.getByRole("dialog", { name: "Edit connection" });
  await editor.getByLabel("Name", { exact: true }).fill("Renamed copy");
  await editor.getByRole("button", { name: "Save" }).click();
  await editor.waitFor({ state: "hidden" });
  await menu("Renamed copy", "Delete connection");
  if (process.env.EXPLORER_SHOT) await page.screenshot({ path: process.env.EXPLORER_SHOT });
  await page.getByRole("dialog", { name: "Delete connection" }).getByRole("button", { name: "Delete connection" }).click();
  await page.getByRole("button", { name: "Renamed copy actions", exact: true }).waitFor({ state: "hidden" });
  assert.ok(page.url().includes("/editor"), "the connection form opens over the editor");
  async function setSQL(sql) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.type(sql);
  }
  await setSQL("SELECT label FROM probe;");
  await page.getByRole("button", { name: /^Run/ }).first().click();
  try { await page.getByText("browser-ok").waitFor({ timeout: 10000 }); }
  catch (error) { console.log("result diagnostics:", (await page.locator("body").innerText()).slice(-1000)); throw error; }
  await page.getByRole("switch", { name: "Manual commit" }).click();
  await setSQL("INSERT INTO probe(label) VALUES('should-rollback');");
  await page.getByRole("button", { name: /^Run/ }).first().click();
  await page.getByRole("button", { name: "Rollback", exact: true }).click();
  await page.getByRole("button", { name: "Rollback", exact: true }).waitFor({ state: "hidden" });
  assert.equal(execFileSync("sqlite3", [database, "SELECT count(*) FROM probe WHERE label='should-rollback';"], { encoding: "utf8" }).trim(), "0", "rollback left an inserted row");
  await page.getByRole("switch", { name: "Manual commit" }).click();
  await setSQL("SELECT id, label FROM probe;");
  await page.getByRole("button", { name: /^Run/ }).first().click();
  await page.getByText("browser-ok").waitFor();
  assert.ok(await page.getByRole("button", { name: "Edit rows" }).isDisabled(), "SQLite lacks column-origin metadata, so grid editing must stay disabled");
  const tabsBefore = await page.getByTitle("Close tab").count();
  await page.getByTitle("New query tab").click();
  await page.waitForFunction(count => document.querySelectorAll('[title="Close tab"]').length === count + 1, tabsBefore);
  await page.getByTitle("Close tab").last().click();
  await page.waitForFunction(count => document.querySelectorAll('[title="Close tab"]').length === count, tabsBefore);
  assert.equal(await page.getByTitle("Close tab").count(), tabsBefore, "tab did not close");
  console.log("Browser E2E passed: desktop sign-in, connection, query, transaction rollback, tab open/close; SQLite grid editing is unavailable");
} finally {
  await browser?.close();
  if (child.exitCode === null) {
    const exited = new Promise(resolve => child.once("exit", resolve));
    child.kill("SIGTERM");
    await Promise.race([exited, new Promise(resolve => setTimeout(resolve, 5000))]);
    if (child.exitCode === null) child.kill("SIGKILL");
  }
  await rm(directory, { recursive: true, force: true });
  if (keychainID && process.platform === "darwin") {
    try { execFileSync("security", ["delete-generic-password", "-s", "Rowset", "-a", `desktop-${keychainID}`], { stdio: "ignore" }); } catch { /* already gone */ }
  }
}
