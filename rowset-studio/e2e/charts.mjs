/* global process, setTimeout, console, fetch, document, localStorage */
// Result charts, end to end in the real app: a result the row limit cut
// short is charted from the full result in the database, every chart type
// draws, exports download, the split view shows the grid, a chart is
// remembered per query, and a dark theme redraws.
//
// DuckDB by default (a dataset made from a generated CSV). Another engine:
//   node e2e/charts.mjs --csv sales.csv          writes the same data as CSV, to load it there
//   CHART_CONNECTION='{"name":"…","engine":"postgres",…}' CHART_TABLE=sales node e2e/charts.mjs
// Engines without SQL aggregation: CHART_QUERY='<query>' CHART_EXPECT='<regex in its result>'.
// CHART_SHOTS=<dir> saves screenshots there; CHART_ENGINE_LABEL names the engine in them.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { chromium } from "playwright-core";

// ---- the data: 2 years of orders, deterministic -------------------------------------------
const regions = ["AMER", "APAC", "EMEA", "LATAM", "MEA"];
const products = [["Audit Log", "Service"], ["Backup", "Service"], ["Studio Seat", "License"], ["Core Node", "License"], ["Support Plan", "Support"], ["Training", "Support"], ["Gateway", "Hardware"], ["Sensor", "Hardware"]];
const channels = ["Direct", "Partner", "Online"];
function salesRows(count = 30000) {
  let seed = 7;
  const random = () => ((seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648);
  const start = Date.UTC(2024, 0, 1);
  const rows = [];
  for (let i = 0; i < count; i++) {
    const day = Math.floor((i / count) * 730);
    const date = new Date(start + day * 86400000).toISOString().slice(0, 10);
    const [product, category] = products[Math.floor(random() * products.length)];
    const units = 1 + Math.floor(random() * 9);
    const price = Math.round((20 + random() * 180 + (day / 730) * 40) * 100) / 100;
    const revenue = Math.round(units * price * 100) / 100;
    const cost = Math.round(revenue * (0.35 + random() * 0.3) * 100) / 100;
    rows.push([i + 1, date, regions[Math.floor(random() * regions.length)], product, category, units, price, revenue, cost, channels[Math.floor(random() * channels.length)]]);
  }
  return rows;
}
const columns = ["order_id", "order_date", "region", "product", "category", "units", "unit_price", "revenue", "cost", "channel"];
const rows = salesRows();
const csv = [columns.join(","), ...rows.map(row => row.join(","))].join("\n") + "\n";
if (process.argv[2] === "--csv") { await writeFile(process.argv[3], csv); console.log(`wrote ${rows.length} rows to ${process.argv[3]}`); process.exit(0); }

const revenueByRegion = Object.fromEntries(regions.map(region => [region, rows.filter(row => row[2] === region).reduce((sum, row) => sum + row[7], 0)]));
const totalRevenue = rows.reduce((sum, row) => sum + row[7], 0);

const root = resolve(import.meta.dirname, "../..");
const binary = process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset");
const chrome = process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
const shots = process.env.CHART_SHOTS;
const table = process.env.CHART_TABLE || "data";
const custom = process.env.CHART_CONNECTION ? JSON.parse(process.env.CHART_CONNECTION) : null;
const directory = await mkdtemp(join(tmpdir(), "rowset-charts-"));
let desktop;
let browser;
async function waitFor(predicate, label, attempts = 160) {
  for (let i = 0; i < attempts; i++) {
    try { const value = await predicate(); if (value) return value; } catch { /* still starting */ }
    await new Promise(resolve => setTimeout(resolve, 250));
  }
  throw new Error(`${label} did not become ready`);
}
try {
  desktop = spawn(binary, ["desktop"], { env: { ...process.env, ROWSET_DESKTOP_DIR: directory, ROWSET_SECRET_STORE: "file", ROWSET_DESKTOP_NO_BROWSER: "1", ROWSET_DETACHED: "1" }, stdio: "ignore" });
  const state = await waitFor(async () => { const value = JSON.parse(await readFile(join(directory, "instance.json"), "utf8")); return (await fetch(`http://127.0.0.1:${value.port}/readyz`)).ok && value; }, "desktop");
  const base = `http://127.0.0.1:${state.port}`;
  async function request(path, method = "GET", body, authorization, raw) {
    const response = await fetch(base + path, { method, headers: { ...(body && !raw ? { "content-type": "application/json" } : {}), ...(authorization ? { authorization } : {}) }, body: raw ?? (body ? JSON.stringify(body) : undefined) });
    const data = await response.json();
    assert.ok(response.ok, `${method} ${path}: ${JSON.stringify(data)}`);
    return data;
  }
  const opened = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  const auth = await request("/api/auth/local", "POST", { ticket: opened.ticket });
  const token = `Bearer ${auth.accessToken}`;
  const connectionName = custom?.name ?? "Sales (DuckDB)";
  const connection = custom
    ? await request("/api/connections", "POST", custom, token)
    : await request(`/api/local/datasets?name=${encodeURIComponent(connectionName)}&file=sales.csv`, "POST", undefined, token, csv);
  const engine = custom?.engine ?? "duckdb";
  const label = process.env.CHART_ENGINE_LABEL ?? { duckdb: "DuckDB", postgres: "PostgreSQL", sqlite: "SQLite", mysql: "MySQL", mariadb: "MariaDB", clickhouse: "ClickHouse", mssql: "SQL Server" }[engine] ?? engine;
  assert.ok(connection.id);

  const ticket = await request("/api/local/open", "POST", undefined, `Bearer ${state.key}`);
  browser = await chromium.launch({ executablePath: chrome, headless: true, args: ["--no-sandbox"] });
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: shots ? 2 : 1, acceptDownloads: true });
  // A taller results panel, as a user would drag it, so the chart has room.
  await context.addInitScript(() => { if (!localStorage.getItem("rowset.editor.bottom")) localStorage.setItem("rowset.editor.bottom", "640"); });
  const page = await context.newPage();
  page.on("pageerror", error => { console.log("page error:", error.message); });
  await page.goto(`${base}/connections?desktop=browser-charts#local=${ticket.ticket}`);
  await page.getByRole("heading", { name: "Connections" }).waitFor();
  await page.getByRole("row", { name: new RegExp(connectionName.replace(/[()]/g, "\\$&")) }).getByRole("button", { name: "Open" }).click();
  await page.getByTitle("New query tab").waitFor();
  // Room for the chart: the editor pane gives way to the results.
  async function run(sql, expectText) {
    await page.locator(".monaco-editor .view-lines").first().click();
    await page.keyboard.press("ControlOrMeta+A");
    await page.keyboard.press("Backspace");
    await page.keyboard.insertText(sql);
    await page.getByRole("button", { name: /^Run/ }).first().click();
    try { await page.getByText(expectText, { exact: typeof expectText === "string" }).first().waitFor({ timeout: 20000 }); }
    catch (error) { console.log("query diagnostics:", (await page.locator("body").innerText()).slice(-1500)); throw error; }
  }
  const status = page.getByTestId("chart-status");
  async function drawn() {
    // Canvas pixels that aren't background: the chart actually drew something.
    await page.waitForTimeout(700);
    return page.getByTestId("chart-canvas").evaluate(element => {
      const canvas = element.querySelector("canvas");
      if (!canvas) return 0;
      const context = canvas.getContext("2d");
      const { data } = context.getImageData(0, 0, canvas.width, canvas.height);
      let painted = 0;
      for (let i = 3; i < data.length; i += 16) if (data[i] > 0) painted++;
      return painted;
    });
  }
  async function shot(name) {
    if (!shots) return;
    await page.waitForTimeout(400);
    await page.screenshot({ path: join(shots, `${label.toLowerCase().replace(/\s+/g, "-")}-${name}.png`) });
  }
  async function chooseType(name) { await page.getByRole("radio", { name, exact: true }).click(); }
  async function pick(label, value) {
    await page.getByLabel(label, { exact: true }).click();
    await page.locator(`[role=option][data-value="${value}"]`).click();
  }
  async function exportCSVText() {
    const download = page.waitForEvent("download");
    await page.getByRole("button", { name: "Export", exact: true }).click();
    await page.getByRole("menuitem", { name: "Chart data as CSV" }).click();
    return readFile(await (await download).path(), "utf8");
  }
  const sumCSV = (text, from = 1) => text.trim().split("\n").slice(1).reduce((sum, line) => sum + line.split(",").slice(from).reduce((s, v) => s + (Number(v) || 0), 0), 0);
  const close = (a, b, label) => assert.ok(Math.abs(a - b) <= Math.max(0.5, Math.abs(b) * 1e-6), `${label}: ${a} vs ${b}`);

  // Document engines: the chart opens each document into its fields and
  // charts the loaded documents; a pipeline aggregates in the database.
  async function documentScenario() {
    await run("db.sales.find({}).limit(5000)", /numberDouble/);
    await page.getByRole("button", { name: "Chart", exact: true }).click();
    await status.filter({ hasText: "of 5,000 loaded rows charted" }).waitFor();
    assert.equal(await page.getByRole("radio", { name: "Line", exact: true }).getAttribute("aria-checked"), "true", "a date field and numbers suggest a line");
    assert.equal(await page.getByLabel("X axis").getAttribute("data-value"), "order_date");
    await page.getByLabel("Chart data").click();
    assert.equal(await page.locator('[role=option][data-value="database"]').isDisabled(), true, "no full-result aggregation without SQL");
    await page.keyboard.press("Escape");
    assert.ok(await drawn() > 500);
    await pick("Series 1 column", "revenue");
    for (let i = await page.getByTestId("series-row").count(); i > 1; i--) await page.getByRole("button", { name: `Remove series ${i}` }).click();
    await pick("Split by", "region");
    await pick("Time bucket", "month");
    assert.ok(await drawn() > 500);
    await shot("line-documents");
    await chooseType("Scatter");
    assert.ok(await drawn() > 300);
    await chooseType("Histogram");
    assert.ok(await drawn() > 300);
    await chooseType("Box plot");
    assert.ok(await drawn() > 300);

    await run('db.sales.aggregate([{ "$group": { "_id": "$region", "total_revenue": { "$sum": "$revenue" }, "orders": { "$sum": 1 } } }])', /total_revenue/);
    await page.getByRole("button", { name: "Chart", exact: true }).click();
    assert.equal(await page.getByRole("radio", { name: "Bar", exact: true }).getAttribute("aria-checked"), "true", "a category and numbers suggest bars");
    const bars = await exportCSVText();
    for (const region of regions) close(Number(bars.split("\n").find(line => line.startsWith(`${region},`)).split(",")[1]), revenueByRegion[region], `pipeline ${region}`);
    await pick("Series 2 axis", "right");
    await pick("Series 2 type", "line");
    assert.ok(await drawn() > 500);
    await shot("bar-line-pipeline");
    await chooseType("Donut");
    assert.ok(await drawn() > 500);
    await shot("donut-pipeline");
  }

  // Other engines (Elasticsearch, Cassandra, Redis): one query whose loaded
  // rows chart as suggested, then as bars and a pie.
  async function rowsScenario() {
    await run(process.env.CHART_QUERY, new RegExp(process.env.CHART_EXPECT));
    await page.getByRole("button", { name: "Chart", exact: true }).click();
    await status.filter({ hasText: "loaded row" }).waitFor();
    assert.ok(await drawn() > 300, "suggested chart drew");
    // CHART_CSV_EXPECT: a regex the suggested chart's data must match.
    if (process.env.CHART_CSV_EXPECT) assert.match(await exportCSVText(), new RegExp(process.env.CHART_CSV_EXPECT));
    await shot("suggested");
    await chooseType("Bar");
    assert.ok(await drawn() > 300, "bar chart drew");
    await shot("bar");
    await chooseType("Pie");
    assert.ok(await drawn() > 300, "pie chart drew");
  }

  if (engine === "mongodb") await documentScenario();
  else if (process.env.CHART_QUERY) await rowsScenario();
  else {
  // 1. Revenue over time per region, from 30,000 rows the 10,000-row limit cuts short:
  //    the chart opens on the full result, aggregated in the database.
  await run(`SELECT order_date, region, revenue FROM ${table}`, "order_date");
  await page.getByText(/Result limited|10,000 rows|limited/i).first().waitFor({ timeout: 5000 }).catch(() => {});
  await page.getByRole("button", { name: "Chart", exact: true }).click();
  await status.filter({ hasText: `Full result aggregated in ${label}` }).waitFor({ timeout: 30000 });
  assert.equal(await page.getByRole("radio", { name: "Line", exact: true }).getAttribute("aria-checked"), "true", "time + measure suggests a line");
  assert.match(await status.innerText(), /by (week|month|day)/);
  assert.ok(await drawn() > 500, "line chart drew");
  close(sumCSV(await exportCSVText()), totalRevenue, "full-result revenue");
  await page.getByRole("button", { name: "Show SQL" }).click();
  assert.match(await page.getByTestId("chart-sql").innerText(), /GROUP BY/i);
  await shot("line-full-result");
  await page.getByRole("button", { name: "Hide SQL" }).click();

  // The loaded rows tell a smaller story, and say so.
  await pick("Chart data", "loaded");
  await status.filter({ hasText: "of 10,000 loaded rows charted" }).waitFor();
  await page.getByRole("button", { name: /chart the full result in/ }).waitFor();
  assert.ok(sumCSV(await exportCSVText()) < totalRevenue * 0.5);
  await page.getByRole("button", { name: /chart the full result in/ }).click();
  await status.filter({ hasText: "Full result aggregated" }).waitFor({ timeout: 30000 });

  // 2. Per-region bars, stacked areas, pie, donut, heatmap: all from the database.
  await chooseType("Bar");
  await pick("Stacking", "stacked");
  await pick("Time bucket", "quarter");
  await status.filter({ hasText: "by quarter" }).waitFor({ timeout: 30000 });
  const quarters = await exportCSVText();
  assert.equal(quarters.trim().split("\n").length - 1, 8, "two years make 8 quarters");
  close(sumCSV(quarters), totalRevenue, "quarterly revenue");
  assert.ok(await drawn() > 500);
  await shot("bar-stacked-quarter");
  await chooseType("Area");
  await pick("Stacking", "percent");
  await status.filter({ hasText: "Full result aggregated" }).waitFor({ timeout: 30000 });
  assert.ok(await drawn() > 500);
  await shot("area-100-percent");
  await chooseType("Pie");
  await status.filter({ hasText: "Full result aggregated" }).waitFor({ timeout: 30000 });
  const pie = await exportCSVText();
  for (const region of regions) close(Number(pie.split("\n").find(line => line.startsWith(`${region},`)).split(",")[1]), revenueByRegion[region], `pie ${region}`);
  await shot("pie-region");
  await chooseType("Donut");
  assert.ok(await drawn() > 500);
  await chooseType("Heatmap");
  await status.filter({ hasText: "Full result aggregated" }).waitFor({ timeout: 30000 });
  assert.ok(await drawn() > 500);
  await shot("heatmap-region-time");

  // 3. Loaded-row charts: scatter, bubble, histogram, box plot.
  await run(`SELECT category, units, unit_price, revenue, cost FROM ${table} WHERE order_id <= 3000`, "unit_price");
  await page.getByRole("button", { name: "Chart", exact: true }).click();
  await status.waitFor();
  assert.equal(await page.getByRole("radio", { name: "Bar", exact: true }).getAttribute("aria-checked"), "true", "category + measures suggests bars");
  await chooseType("Scatter");
  assert.ok(await drawn() > 300);
  await chooseType("Bubble");
  assert.ok(await drawn() > 300);
  await shot("bubble");
  await chooseType("Histogram");
  assert.ok(await drawn() > 300);
  await chooseType("Box plot");
  assert.ok(await drawn() > 300);
  await shot("boxplot-category");

  // 4. Stock and range charts from a daily summary.
  await run(`SELECT order_date AS day, AVG(cost) * 1.9 AS open_price, MAX(revenue) AS high_price, MIN(cost) AS low_price, AVG(revenue) AS close_price FROM ${table} WHERE order_date >= '2025-10-01' GROUP BY order_date ORDER BY order_date`, "close_price");
  await page.getByRole("button", { name: "Chart", exact: true }).click();
  await chooseType("Stock (OHLC)");
  assert.equal(await page.getByLabel("open", { exact: true }).getAttribute("data-value"), "open_price");
  assert.ok(await drawn() > 300);
  await shot("candlestick");
  await chooseType("Range area");
  assert.ok(await drawn() > 300);

  // 5. Exports: PNG and SVG download as images.
  let download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: "PNG image (2×)" }).click();
  const png = await readFile(await (await download).path());
  assert.equal(png.subarray(1, 4).toString(), "PNG");
  download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export", exact: true }).click();
  await page.getByRole("menuitem", { name: "SVG vector image" }).click();
  assert.match(await readFile(await (await download).path(), "utf8"), /^<svg[\s\S]*<\/svg>\s*$/);

  // 6. Split view: the grid beside the chart; a chart is remembered per query.
  await page.getByRole("button", { name: "Split", exact: true }).click();
  await page.getByTestId("chart-split-grid").waitFor();
  await page.getByTestId("chart-canvas").waitFor();
  await page.waitForTimeout(500);
  await shot("split-range");
  await page.getByRole("button", { name: "Grid", exact: true }).click();
  await page.getByTestId("chart-canvas").waitFor({ state: "detached" });
  await run(`SELECT order_date AS day, AVG(cost) * 1.9 AS open_price, MAX(revenue) AS high_price, MIN(cost) AS low_price, AVG(revenue) AS close_price FROM ${table} WHERE order_date >= '2025-10-01' GROUP BY order_date ORDER BY order_date;`, "close_price");
  await page.getByRole("button", { name: "Chart", exact: true }).click();
  assert.equal(await page.getByRole("radio", { name: "Range area", exact: true }).getAttribute("aria-checked"), "true", "the query's chart is remembered");

  // 7. Dark theme, horizontal top-N bars with data labels.
  await run(`SELECT product, revenue FROM ${table}`, "product");
  await page.getByRole("button", { name: "Chart", exact: true }).click();
  await status.filter({ hasText: "Full result aggregated" }).waitFor({ timeout: 30000 });
  await pick("Sort", "value-desc");
  await page.getByText("Horizontal", { exact: true }).click();
  await page.getByText("Data labels", { exact: true }).click();
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await status.filter({ hasText: "Full result aggregated" }).waitFor({ timeout: 30000 });
  assert.ok(await drawn() > 500);
  await shot("bar-horizontal-dark");
  await page.evaluate(() => document.documentElement.classList.remove("dark"));

  // 8. Nothing to chart says why instead of drawing nothing.
  await run(`SELECT region FROM ${table} WHERE 1 = 0`, "region");
  await page.getByRole("button", { name: "Chart", exact: true }).click();
  await page.getByText(/no rows|Nothing to chart|No rows/i).first().waitFor();
  }
  console.log(`charts e2e passed on ${label}`);
} finally {
  await browser?.close();
  if (desktop && desktop.exitCode === null) {
    const exited = new Promise(resolve => desktop.once("exit", resolve));
    desktop.kill("SIGTERM");
    await Promise.race([exited, new Promise(resolve => setTimeout(resolve, 5000))]);
    if (desktop.exitCode === null) desktop.kill("SIGKILL");
  }
  await rm(directory, { recursive: true, force: true });
  if (shots) await mkdir(shots, { recursive: true });
}
