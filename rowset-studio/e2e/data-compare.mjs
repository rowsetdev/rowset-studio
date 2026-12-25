/* global console, process, window, Response, URL, requestAnimationFrame */
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve, join, extname } from "node:path";
import { chromium } from "playwright-core";

// Exercise the production UI with deliberately late responses, including a
// transport that ignores cancellation. No database or running Core is needed.
const dist = resolve(import.meta.dirname, "../dist");
const browser = await chromium.launch({
  executablePath: process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  headless: true,
  args: ["--no-sandbox"],
  timeout: 30000,
});
try {
  const page = await browser.newPage();
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const columns = [{ name: "id", dataType: "INTEGER", pk: true }, { name: "label", dataType: "TEXT" }];
  await page.route("http://rowset.test/**", async route => {
    const path = new URL(route.request().url()).pathname;
    if (path.startsWith("/api/")) {
      let json;
      if (path === "/api/auth/refresh") json = { accessToken: "fixture", user: { user_id: "test", org_id: "test", role: "admin" } };
      else if (path === "/api/meta/instance") json = { mode: "personal", desktop: false, engineCapabilities: {} };
      else if (path === "/api/grid-settings") json = { saved: false, density: "default", digitGroups: false };
      else if (path === "/api/connections") json = { connections: ["source", "target"].map(id => ({ id, name: id, engine: "sqlite", database: "fixture", environment: "dev", nodes: [] })) };
      else if (path.endsWith("/databases")) json = { databases: ["fixture"] };
      else if (path.endsWith("/schema")) json = { schemas: [{ name: "main", tables: ["alpha", "beta"].map(name => ({ name, columns })) }] };
      else throw new Error(`Unexpected API request: ${path}`);
      return route.fulfill({ json });
    }
    const asset = path.startsWith("/assets/") || path === "/favicon.svg" ? path.slice(1) : "index.html";
    const types = { ".js": "text/javascript", ".css": "text/css", ".html": "text/html", ".svg": "image/svg+xml", ".ttf": "font/ttf" };
    await route.fulfill({ body: await readFile(join(dist, asset)), contentType: types[extname(asset)] || "application/octet-stream" });
  });
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);
    window.comparisons = [];
    window.fetch = (url, init) => {
      if (!String(url).endsWith("/query")) return originalFetch(url, init);
      if (JSON.parse(init.body).maxRows > 10000) return Promise.resolve(new Response(JSON.stringify({ error: { code: "BAD_REQUEST", message: "maxRows must be between 0 and 10000" } }), { status: 400 }));
      return new Promise(resolve => {
        const entry = { signal: init.signal, sql: JSON.parse(init.body).sql, finish: () => {
          const label = String(url).includes("/source/") ? "source value" : "target value";
          resolve(new Response(JSON.stringify({ columns: ["id", "label"], rows: [[1, label]], rowCount: 1, durationMs: 1, truncated: window.comparisonTruncated }), { headers: { "content-type": "application/json" } }));
        } };
        window.comparisons.push(entry);
      });
    };
  });
  await page.goto("http://rowset.test/data-compare");
  await page.getByRole("heading", { name: "Data comparison", exact: true }).waitFor();
  console.log("Data comparison fixture ready");
  const source = page.locator("section").filter({ has: page.getByRole("heading", { name: "Source", exact: true }) });
  const target = page.locator("section").filter({ has: page.getByRole("heading", { name: "Target", exact: true }) });
  async function choose(scope, label, value) {
    await scope.getByText(label, { exact: true }).locator("..").getByRole("button").click();
    await page.getByRole("option", { name: value, exact: true }).click();
  }
  await choose(source, "Connection", "source");
  await choose(source, "Table", "alpha");
  await choose(target, "Connection", "target");
  await choose(target, "Table", "alpha");
  async function start() {
    const before = await page.evaluate(() => window.comparisons.length);
    await page.getByRole("button", { name: "Compare", exact: true }).click();
    await page.waitForFunction(count => window.comparisons.length === count + 2, before);
    return before;
  }
  async function finish(start) {
    await page.evaluate(start => { for (const entry of window.comparisons.slice(start, start + 2)) entry.finish(); }, start);
    await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  }
  const old = await start();
  await choose(target, "Table", "beta");
  assert.ok(await page.evaluate(start => window.comparisons.slice(start).every(entry => entry.signal.aborted), old));
  await choose(page, "Rows read per side", "200,000");
  await page.evaluate(() => { window.comparisonTruncated = true; });
  const latest = await start();
  assert.match(await page.evaluate(start => window.comparisons[start].sql, latest), /LIMIT 200000$/);
  await finish(old);
  assert.ok(await page.getByRole("button", { name: "Reading…", exact: true }).isDisabled(), "old completion stopped the new comparison");
  assert.equal(await page.getByRole("button", { name: "Sync draft", exact: true }).count(), 0, "stale results became visible");
  await finish(latest);
  await page.getByText(/This comparison is partial:/).waitFor();
  await page.getByRole("button", { name: "Sync draft", exact: true }).click();
  const preview = page.locator("pre");
  await preview.waitFor();
  assert.match((await preview.innerText()).replaceAll("\u00a0", " "), /UPDATE "main"\."beta" SET "label" = 'source value' WHERE "id" = 1/);
  await page.getByRole("button", { name: "Show differences", exact: true }).click();

  for (const change of [
    () => choose(page, "Match rows on", "label"),
    () => choose(page, "Rows read per side", "1,000"),
    () => page.getByRole("button", { name: "Swap source and target", exact: true }).click(),
  ]) {
    const pending = await start();
    await change();
    assert.ok(await page.evaluate(start => window.comparisons.slice(start).every(entry => entry.signal.aborted), pending));
    await finish(pending);
    assert.equal(await page.getByRole("button", { name: "Sync draft", exact: true }).count(), 0);
    assert.ok(await page.getByRole("button", { name: "Compare", exact: true }).isEnabled());
  }
  const pending = await start();
  await page.getByTitle("Connections", { exact: true }).click();
  await page.getByRole("heading", { name: "Connections", exact: true }).waitFor();
  assert.ok(await page.evaluate(start => window.comparisons.slice(start).every(entry => entry.signal.aborted), pending), "leaving the page did not cancel reads");
  await finish(pending);
  assert.deepEqual(errors, []);
  console.log("Data comparison E2E passed: stale responses, overlapping reads, target-bound draft, key/limit/swap changes and unmount cancellation");
} finally {
  await browser.close();
}
