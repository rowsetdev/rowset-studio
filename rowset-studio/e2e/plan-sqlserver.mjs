/* global console, process, document, URL */
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { resolve, join } from "node:path";
import { chromium } from "playwright-core";

// Parse and draw a SQL Server plan whose object names carry markup and a
// closing bracket. Names come from the database, so they must be shown as
// text, and the suggested CREATE INDEX must quote them. No Core is needed.
const source = resolve(import.meta.dirname, "../src/features/plan/executionflow");
const evil = `t]<img src=x data-injected=1>`;
const xmlName = (name) => `[${name.replace(/]/g, "]]")}]`.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
const plan = `<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan" Version="1.6"><BatchSequence><Batch><Statements>
<StmtSimple StatementText="SELECT * FROM t" StatementType="SELECT"><QueryPlan>
<MissingIndexes><MissingIndexGroup Impact="90"><MissingIndex Database="[db]" Schema="[dbo]" Table="${xmlName(evil)}">
<ColumnGroup Usage="EQUALITY"><Column Name="${xmlName("id]x")}" ColumnId="1"/></ColumnGroup></MissingIndex></MissingIndexGroup></MissingIndexes>
<RelOp NodeId="0" PhysicalOp="Key Lookup" LogicalOp="Key Lookup" EstimateRows="1" EstimatedTotalSubtreeCost="1">
<Warnings><ColumnsWithNoStatistics><ColumnReference Column="id"/></ColumnsWithNoStatistics></Warnings>
<IndexScan Lookup="1"><Object Database="[db]" Schema="[dbo]" Table="${xmlName(evil)}" Index="[pk]"/></IndexScan>
</RelOp></QueryPlan></StmtSimple></Statements></Batch></BatchSequence></ShowPlanXML>`;

const browser = await chromium.launch({
  executablePath: process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  headless: true,
  args: ["--no-sandbox"],
  timeout: 30000,
});
try {
  const page = await browser.newPage();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await page.route("http://rowset.test/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === "/") return route.fulfill({ body: "<!doctype html><div id=plan></div>", contentType: "text/html" });
    if (!path.endsWith(".js")) return route.fulfill({ status: 404, body: "" });
    await route.fulfill({ body: await readFile(join(source, path)), contentType: "text/javascript" });
  });
  await page.goto("http://rowset.test/");
  const result = await page.evaluate(async (text) => {
    const { parsePlan } = await import("/parsers/sqlserver.js");
    const { renderPlan } = await import("/view.js");
    const parsed = parsePlan(text);
    const host = document.getElementById("plan");
    // As PlanPanel draws it.
    parsed.statements.forEach((statement, index) => host.appendChild(renderPlan(statement, index, { single: true, hideText: true })));
    return {
      ok: parsed.ok,
      table: parsed.statements[0].root.objTable,
      sql: parsed.statements[0].findings.find((f) => f.sql)?.sql ?? "",
      injected: document.querySelectorAll("[data-injected]").length,
      text: host.textContent,
    };
  }, plan);
  assert.equal(result.ok, true);
  assert.equal(result.table, evil, "a doubled ] in a plan name reads back as one ]");
  assert.equal(result.injected, 0, "plan object names were drawn as markup");
  assert.ok(result.text.includes("<img src=x data-injected=1>"), "the name is shown as text");
  assert.ok(result.sql.includes("ON [dbo].[t]]<img src=x data-injected=1>] ([id]]x])"), `CREATE INDEX quoting: ${result.sql}`);
  assert.deepEqual(errors, []);
  console.log("SQL Server plan E2E passed: object names shown as text and quoted in the CREATE INDEX script");
} finally {
  await browser.close();
}
