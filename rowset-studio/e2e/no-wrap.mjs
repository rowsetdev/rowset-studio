/* global process, Buffer, setTimeout, console, fetch, document, getComputedStyle, NodeFilter, innerWidth */
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { resolve, join } from "node:path";
import { chromium } from "playwright-core";

const root = resolve(import.meta.dirname, "../..");
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const directory = await mkdtemp(join(tmpdir(), "rowset-no-wrap-"));
const database = join(directory, "browser.sqlite");
execFileSync("sqlite3", [database, "CREATE TABLE a_table_with_a_rather_long_name(id INTEGER PRIMARY KEY, a_column_with_a_rather_long_name TEXT, probe_id INTEGER REFERENCES probe(id)); CREATE TABLE probe(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO probe VALUES(1,'browser-ok');"]);
const child = spawn(binary, ["desktop"], { env: { ...process.env, ROWSET_DESKTOP_DIR: directory, ROWSET_DESKTOP_NO_BROWSER: "1", ROWSET_DETACHED: "1" }, stdio: "ignore" });
let browser;
let keychainID;
const problems = [];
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
  const token = `Bearer ${auth.accessToken}`;
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  page.setDefaultTimeout(10000);
  let screens = 0;

  // Every visible text must be unable to wrap, and one that does not fit must
  // end in an ellipsis or sit in something that scrolls.
  async function check(name) {
    await page.waitForTimeout(250);
    screens++;
    if (process.env.WRAP_SHOTS) await page.screenshot({ path: join(process.env.WRAP_SHOTS, `${String(screens).padStart(2, "0")}-${name.replace(/\W+/g, "-")}.png`) });
    const found = await page.evaluate(() => {
      const out = [];
      const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      while (texts.nextNode()) {
        const node = texts.currentNode, parent = node.parentElement, text = node.data.trim();
        if (!text || !parent || parent.closest("script, style, option, textarea, .monaco-editor, .monaco-aria-container, .sr-only, [aria-hidden=true], svg")) continue;
        const range = document.createRange();
        range.selectNodeContents(node);
        const box = range.getBoundingClientRect();
        if (!box.width || !parent.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
        const short = `<${parent.tagName.toLowerCase()}> ${text.slice(0, 90)}`;
        if (getComputedStyle(parent).textWrapMode !== "nowrap") out.push(`can wrap: ${short}`);
        let right = box.right;
        // SQL, results and errors scroll sideways as a whole.
        const keepsBreaks = getComputedStyle(parent).whiteSpaceCollapse === "preserve";
        for (let item = parent; item; item = item.parentElement) {
          const style = getComputedStyle(item), edge = item.getBoundingClientRect();
          if (["auto", "scroll"].includes(style.overflowX)) break;
          if (style.overflowX !== "visible" && right > edge.right + 1.5) {
            if (style.textOverflow !== "ellipsis") { out.push(`cut without an ellipsis: ${short}`); break; }
            right = edge.right;
          }
          if (!["inline", "contents"].includes(style.display) && !keepsBreaks && right > edge.right + 1.5) {
            out.push(`runs out of its box: ${short}`);
            break;
          }
          if (style.position === "fixed" || item === document.body) {
            if (right > innerWidth + 1) out.push(`runs off the screen: ${short}`);
            break;
          }
        }
      }
      for (const item of document.querySelectorAll("button, input")) {
        const box = item.getBoundingClientRect(), panel = item.parentElement.closest("section, [role=dialog], main");
        if (box.width && panel && item.checkVisibility() && box.right > panel.getBoundingClientRect().right + 1.5 && !item.closest(".overflow-x-auto, .overflow-auto, .overflow-y-auto, .monaco-editor")) out.push(`a control runs out of its box: ${item.getAttribute("aria-label") ?? item.innerText}`);
      }
      if (document.scrollingElement.scrollTop) out.push("the page itself has scrolled");
      if (document.scrollingElement.scrollWidth > innerWidth + 1) out.push(`the page scrolls sideways: ${document.scrollingElement.scrollWidth}px`);
      return [...new Set(out)];
    });
    problems.push(...found.map(text => `${name} · ${text}`));
    // At the usual size, a text of Studio's own is short enough to read whole.
    if (page.viewportSize().width === 1280) problems.push(...(await page.evaluate(() => [...document.querySelectorAll("p, h1, h2, h3, label span, dd")].filter(item => item.checkVisibility() && !item.closest("[data-user-text]") && getComputedStyle(item).textOverflow === "ellipsis" && item.scrollWidth > item.clientWidth + 1).map(item => item.textContent.trim().slice(0, 120)))).map(text => `${name} · too long at 1280px: ${text}`));
  }
  const dialog = () => page.getByRole("dialog").last();
  const cancel = async () => { await dialog().getByRole("button", { name: /^(Cancel|Close)$/ }).first().click(); await page.getByRole("dialog").first().waitFor({ state: "hidden" }); };
  const open = async (path, name) => { await page.goto(`${base}${path}`); await page.waitForLoadState("networkidle"); await check(name); };

  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  await page.goto(`${base}/connections?desktop=no-wrap#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await check("connections, none yet");
  await open("/editor", "editor without a connection");
  await open("/activity", "activity, empty");
  await page.getByRole("button", { name: "Row backups" }).click();
  await check("row backups, empty");
  await open("/schedules", "schedules without a connection");
  const connection = await request("/api/connections", "POST", { name: "Browser fixture", engine: "sqlite", host: "localhost", port: 1, database, environment: "dev", connectionUsername: "local", password: "local" }, token);
  await request("/api/connections", "POST", { name: "A second connection with a long name for a narrow place", engine: "sqlite", host: "localhost", port: 1, database, environment: "prod", connectionUsername: "local", password: "local", readOnly: true }, token);

  for (const [width, size] of [[1280, "1280px"], [1000, "1000px"]]) {
    await page.setViewportSize({ width, height: 800 });
    const at = name => `${size} ${name}`;
    await open("/connections", at("connections"));
    await page.getByRole("button", { name: "New connection" }).click();
    for (const engine of ["PostgreSQL", "MySQL", "SQL Server", "SQLite", "DuckDB", "MongoDB", "Redis", "Valkey", "Cassandra", "Elasticsearch", "CockroachDB"]) {
      await dialog().locator("label").filter({ hasText: /^Engine/ }).getByRole("button").first().click();
      await page.getByRole("option", { name: engine, exact: true }).click();
      for (const part of await dialog().locator("details:not([open]) > summary").all()) await part.click();
      const tunnel = dialog().getByRole("checkbox", { name: /SSH server/ });
      if (await tunnel.count()) await tunnel.check();
      await check(at(`new connection, ${engine}`));
    }
    await cancel();
    const row = page.getByRole("row", { name: /Browser fixture/ });
    await row.getByRole("button", { name: "Delete" }).click();
    await check(at("delete connection"));
    await cancel();
    const analyze = page.getByRole("button", { name: /file/i }).first();
    if (await analyze.count()) { await analyze.click(); await check(at("open a file")); await cancel(); }
    for (const path of ["notebooks", "activity", "schedules", "diagram", "schema-compare", "data-compare", "policies", "account"]) await open(`/${path}`, at(path));
    await open("/schedules", at("schedules"));
    await page.getByRole("button", { name: "New schedule" }).click();
    await check(at("new schedule"));
    await open("/policies", at("policies"));
    const policy = page.getByRole("button", { name: /(New|Add|Create).*(policy|rule)/i }).first();
    await policy.click();
    await check(at("new policy"));
    await open(`/schema-compare?connection=${connection.id}`, at("schema comparison with a source"));

    await open("/editor", at("editor"));
    const setSQL = async sql => { await page.locator(".monaco-editor .view-lines").first().click(); await page.keyboard.press("ControlOrMeta+A"); await page.keyboard.type(sql); };
    const run = async () => { await page.getByRole("button", { name: /^Run/ }).first().click(); };
    await page.getByRole("button", { name: "Browser fixture actions", exact: true }).click();
    await check(at("connection menu"));
    await page.getByRole("menuitem", { name: "Use in this tab" }).click();
    await setSQL("SELECT 1 AS id, 'Ada' AS name, 'Istanbul' AS city, replace(hex(zeroblob(400)), '00', 'x y ') AS a_long_text, NULL AS missing;");
    await run();
    if (process.env.WRAP_SHOTS) { await page.waitForTimeout(800); await page.screenshot({ path: join(process.env.WRAP_SHOTS, "run.png") }); }
    await page.locator("thead").getByText("city", { exact: true }).waitFor();
    await page.getByRole("button", { name: "View", exact: true }).click();
    for (const level of ["Compact", "Roomy", "Default"]) { await page.getByRole("button", { name: level, exact: true }).click(); await check(at(`result grid and its settings, ${level}`)); }
    await page.keyboard.press("Escape");
    await page.locator("tbody td").nth(4).dblclick();
    await check(at("cell inspector"));
    await page.keyboard.press("Escape");
    for (const view of ["Text", "JSON", "Chart", "Grid"]) { await page.getByRole("button", { name: view, exact: true }).first().click(); await check(at(`result as ${view}`)); }
    await page.getByRole("button", { name: "Filter", exact: true }).click();
    await check(at("result filter"));
    await page.getByRole("button", { name: "Explain", exact: true }).click();
    await page.waitForTimeout(800);
    await check(at("plan"));
    await setSQL("SELECT a_column_that_does_not_exist_anywhere, another_one FROM a_table_that_is_not_there WHERE it = 'fails';");
    await run();
    await page.waitForTimeout(500);
    for (const tab of ["Results", "Messages", "History"]) { await page.getByRole("button", { name: tab, exact: true }).first().click(); await check(at(`failed statement, ${tab}`)); }
    await page.getByRole("button", { name: "Assistant", exact: true }).click();
    await check(at("assistant"));
    await page.getByRole("button", { name: "Snippets", exact: true }).click();
    await check(at("snippets"));
    await page.keyboard.press("Escape");
    await page.mouse.click(700, 780);
    await page.getByRole("button", { name: /shut ?down/i }).first().click();
    await check(at("shut down"));
    await cancel();
  }
  // The check itself sees a line that runs out of its card.
  await page.evaluate(() => { const card = document.createElement("div"); card.id = "spill"; card.style.cssText = "position:fixed;top:0;left:0;width:80px;border:1px solid"; card.append(document.createElement("span")); card.firstChild.textContent = "a line that runs out of its card"; document.body.append(card); });
  const before = problems.length;
  await check("spill");
  assert.deepEqual(problems.splice(before), ["spill · runs out of its box: <span> a line that runs out of its card"]);
  await page.evaluate(() => document.getElementById("spill").remove());
  // What does not fit is shown whole on hover.
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.evaluate(() => { const p = document.createElement("p"); p.id = "long"; p.style.cssText = "position:fixed;top:0;left:0;width:80px;z-index:999"; p.textContent = "a line that is too long for its place"; document.body.append(p); });
  await page.locator("#long").hover();
  assert.equal(await page.locator("#long").getAttribute("title"), "a line that is too long for its place");
  assert.deepEqual([...new Set(problems)], [], "text must stay on one line");
  console.log(`No-wrap E2E passed: ${screens} screens`);
} catch (error) {
  if (problems.length) console.log(problems.join("\n"));
  throw error;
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
