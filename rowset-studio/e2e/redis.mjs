/* global process, setTimeout, console, fetch */
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { createServer } from "node:net";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

// Redis commands typed in Studio's editor: a multi-field HSET, the reads
// that show it, and the guardrails on FLUSHDB and administration commands.
const root = resolve(import.meta.dirname, "../..");
const image = JSON.parse(await readFile(join(root, "scripts/audit/images.lock.json"), "utf8")).redis;
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-redis-browser-"));
const name = `rowset-browser-redis-${process.pid}`;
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
  const port = await freePort();
  docker("run", "-d", "--name", name, "--memory=256m", "-p", `127.0.0.1:${port}:6379`, image);
  await waitFor(() => docker("exec", name, "redis-cli", "ping") === "PONG", "Redis");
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
  await request("/api/connections", "POST", { name: "Redis browser fixture", engine: "redis", host: "127.0.0.1", port, database: "0", environment: "dev", tlsMode: "disable" }, `Bearer ${auth.accessToken}`);
  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage();
  await page.goto(`${base}/connections?desktop=browser-redis#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: /Redis browser fixture/ }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  async function run(command) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.press("Backspace");
    await page.keyboard.type(command);
    await page.getByRole("button", { name: /^Run/ }).first().click();
  }
  await run('HSET user:1 name "Ada Lovelace" age 36');
  await waitFor(() => docker("exec", name, "redis-cli", "HGET", "user:1", "name") === "Ada Lovelace", "HSET from Studio");
  await run("HGETALL user:1");
  try { await page.getByText("Ada Lovelace", { exact: true }).first().waitFor({ timeout: 10000 }); }
  catch (error) { console.log("diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }
  // KEYS lists keys through the cursor-based scan, as in the shell.
  await run("KEYS user:*");
  await page.getByText('{"age":"36","name":"Ada Lovelace"}', { exact: true }).first().waitFor();
  await run("FLUSHDB");
  await page.getByText(/DELETE without WHERE/).first().waitFor();
  assert.equal(docker("exec", name, "redis-cli", "EXISTS", "user:1"), "1", "a refused FLUSHDB removed keys");
  await run("CONFIG GET maxmemory");
  await page.getByText(/CONFIG is not one of the data commands/).first().waitFor();
  // Server diagnostics: the slow log opens in a tab of its own and runs; the
  // subcommand that clears it stays refused.
  docker("exec", name, "redis-cli", "CONFIG", "SET", "slowlog-log-slower-than", "0");
  docker("exec", name, "redis-cli", "HGET", "user:1", "age");
  await page.getByRole("button", { name: "Snippets", exact: true }).click();
  await page.getByRole("menuitem", { name: "Slow log", exact: true }).click();
  await page.locator(".monaco-editor .view-lines").filter({ hasText: "SLOWLOG GET 50" }).waitFor();
  await page.getByRole("button", { name: /^Run/ }).first().click();
  try { await page.getByText("HGET user:1 age", { exact: true }).first().waitFor({ timeout: 10000 }); }
  catch (error) { console.log("diagnostics:", (await page.locator("body").innerText()).slice(-1400)); throw error; }
  await page.getByText("duration_us", { exact: true }).first().waitFor();
  // INFO reads as section, field and value rows.
  await run("INFO server");
  await page.getByText("redis_version", { exact: true }).first().waitFor();
  await run("SLOWLOG RESET");
  await page.getByText(/read-only subcommands GET, LEN/).first().waitFor();
  console.log("Redis browser E2E passed: multi-field HSET, HGETALL rows, KEYS listing, FLUSHDB refused, administration commands refused, slow log and INFO as tables");
} finally {
  await browser?.close();
  if (desktop && desktop.exitCode === null) desktop.kill("SIGTERM");
  try { docker("rm", "-fv", name); } catch { /* never started */ }
  await rm(directory, { recursive: true, force: true });
}
