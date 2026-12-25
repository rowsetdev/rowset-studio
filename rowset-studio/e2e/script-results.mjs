/* global console, process, URL, localStorage, requestAnimationFrame */
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve, join, extname } from "node:path";
import { chromium } from "playwright-core";

const dist = resolve(import.meta.dirname, "../dist");
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", headless: true, args: ["--no-sandbox"], timeout: 30000 });
try {
  const page = await browser.newPage();
  const errors = [], requests = [];
  let fail = false;
  page.on("pageerror", error => errors.push(error.message));
  const script = "SELECT 1 AS first_value; SELECT 2 AS second_value;\nGO\nSELECT 3 AS third_value;";
  const document = { version: 1, tabs: [{ id: "script", title: "Batch results", sql: script, connectionId: "sqlserver", database: "fixture" }], activeTabId: "script" };
  await page.addInitScript(() => { localStorage.setItem("rowset.editor.explorer", "collapsed"); });
  await page.route("http://localhost/**", async route => {
    const path = new URL(route.request().url()).pathname;
    if (path.startsWith("/api/")) {
      let json;
      if (path === "/api/auth/refresh") json = { accessToken: "fixture", user: { user_id: "test", org_id: "test", role: "admin" } };
      else if (path === "/api/meta/instance") json = { mode: "personal", desktop: false, engineCapabilities: {} };
      else if (path === "/api/grid-settings") json = { saved: false, density: "default", digitGroups: false };
      else if (path === "/api/connections") json = { connections: [{ id: "sqlserver", name: "SQL Server fixture", engine: "sqlserver", host: "127.0.0.1", port: 1433, database: "fixture", environment: "dev", nodes: [] }] };
      else if (path === "/api/workspace") json = route.request().method() === "PUT" ? { revision: route.request().postDataJSON().revision + 1 } : { revision: 1, document };
      else if (path.endsWith("/databases")) json = { databases: ["fixture"] };
      else if (path.endsWith("/schema")) json = { schemas: [] };
      else if (path.endsWith("/history")) json = { history: [] };
      else if (path === "/api/saved-queries") json = { queries: [] };
      else if (path.endsWith("/query")) {
        const { sql } = route.request().postDataJSON();
        requests.push(sql);
        if (fail) return route.fulfill({ status: 502, json: { error: { code: "EXEC_ERROR", message: "Fixture batch failed" } } });
        const selects = [...sql.matchAll(/SELECT (\d+) AS (\w+)/g)];
        const frames = selects.flatMap(([, value, name], index) => [
          { type: index ? "result" : "columns", columns: [name], columnTypes: ["INTEGER"] },
          { type: "rows", rows: [[Number(value)]] },
          { type: "complete", rowCount: 1, durationMs: 1 },
        ]);
        return route.fulfill({ contentType: "application/x-ndjson", body: frames.map(frame => JSON.stringify(frame)).join("\n") + "\n" });
      } else throw new Error(`Unexpected API request: ${path}`);
      return route.fulfill({ json });
    }
    const asset = path.startsWith("/assets/") || path === "/favicon.svg" ? path.slice(1) : "index.html";
    const types = { ".js": "text/javascript", ".css": "text/css", ".html": "text/html", ".svg": "image/svg+xml", ".ttf": "font/ttf" };
    await route.fulfill({ body: await readFile(join(dist, asset)), contentType: types[extname(asset)] || "application/octet-stream" });
  });
  await page.goto("http://localhost/editor");
  await page.locator(".monaco-editor .view-lines").first().waitFor();
  console.log("Script results fixture ready");
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await page.getByRole("tab", { name: "Result 2", exact: true }).waitFor();
  assert.equal(requests.length, 1, "Run should execute the batch under the cursor");
  console.log("Single batch kept both results");
  requests.length = 0;
  const lastResponse = page.waitForResponse(response => response.url().endsWith("/query") && response.request().postDataJSON().sql.includes("SELECT 3"));
  await page.getByTitle("Run all, files and workspace", { exact: true }).click();
  await page.getByRole("menuitem", { name: /Run all statements/ }).click();
  await lastResponse;
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  assert.equal(requests.length, 2, "GO must separate the script into two requests");
  assert.ok(requests.every(sql => !/^GO$/m.test(sql)), "GO reached the server");
  assert.match(requests[0], /SELECT 1.*SELECT 2/, "semicolons split a T-SQL batch");
  const tabs = page.getByRole("tablist", { name: "Statement results" }).getByRole("tab");
  assert.equal(await tabs.count(), 3, "two SELECTs in the first batch and one in the second must keep all three results");
  for (const [index, column] of ["first_value", "second_value", "third_value"].entries()) {
    await tabs.nth(index).click();
    await page.locator("thead th").filter({ hasText: column }).waitFor({ state: "attached" });
    assert.ok((await page.locator("tbody td").allTextContents()).includes(String(index + 1)), "wrong row in selected result");
  }
  await page.getByRole("button", { name: "Messages", exact: true }).click();
  await page.getByText("2 of 2 statement(s) succeeded.", { exact: true }).waitFor();

  fail = true;
  requests.length = 0;
  await page.getByTitle("Run all, files and workspace", { exact: true }).click();
  await page.getByRole("menuitem", { name: /Run all statements/ }).click();
  await page.getByRole("button", { name: "Messages", exact: true }).click();
  await page.getByText(/0 of 2 statement\(s\) succeeded; stopped at statement 1\./).waitFor();
  assert.equal(requests.length, 1, "script continued after a failed batch");
  assert.deepEqual(errors, []);
  console.log("Script results E2E passed: Run, Run all, GO separators, every result tab/value, batch counts and stop on error");
} finally {
  await browser.close();
}
