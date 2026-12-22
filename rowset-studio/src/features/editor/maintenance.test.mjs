import assert from "node:assert/strict";
import test from "node:test";
import { maintenanceScript, tableStatisticsQuery } from "./maintenance.ts";

const live = (script) => script.split("\n").filter(line => line.trim() && !line.startsWith("--"));

test("each engine has one live statement on the quoted table", () => {
  assert.deepEqual(live(maintenanceScript("postgres", "public", "Order Lines")), ['VACUUM (ANALYZE, VERBOSE) "public"."Order Lines";']);
  assert.deepEqual(live(maintenanceScript("mysql", "shop", "a`b")), ["ANALYZE TABLE `shop`.`a``b`;"]);
  assert.deepEqual(live(maintenanceScript("sqlserver", "dbo", "t]x")), ["UPDATE STATISTICS [dbo].[t]]x] WITH FULLSCAN;"]);
  assert.deepEqual(live(maintenanceScript("mssql", "dbo", "t")), ["UPDATE STATISTICS [dbo].[t] WITH FULLSCAN;"]);
  assert.deepEqual(live(maintenanceScript("sqlite", "main", "t")), ['ANALYZE "main"."t";']);
  assert.deepEqual(live(maintenanceScript("clickhouse", "default", "hits")), ['OPTIMIZE TABLE "default"."hits" FINAL; -- merges all parts; heavy on large tables']);
});

test("heavy operations stay commented out", () => {
  const script = maintenanceScript("postgres", "public", "t");
  assert.match(script, /^-- VACUUM FULL "public"\."t";/m);
  assert.match(script, /^-- REINDEX TABLE "public"\."t";/m);
  assert.match(maintenanceScript("mysql", "shop", "t"), /^-- OPTIMIZE TABLE `shop`\.`t`;/m);
  assert.match(maintenanceScript("sqlserver", "dbo", "o'k"), /^-- DBCC CHECKTABLE \('\[dbo\]\.\[o''k\]'\);/m);
});

test("engines without table maintenance get no script", () => {
  for (const engine of ["cockroachdb", "duckdb", "mongodb", "redis", "elasticsearch", "cassandra"]) assert.equal(maintenanceScript(engine, "s", "t"), null);
});

test("table statistics are two SELECTs on the table's name as a literal", () => {
  for (const engine of ["postgres", "mysql", "mariadb", "sqlserver", "mssql", "clickhouse"]) {
    const query = tableStatisticsQuery(engine, "shop", "it's");
    const statements = live(query).join("\n").split(";").filter(part => part.trim());
    assert.equal(statements.length, 2, engine);
    assert.ok(statements.every(statement => /^\s*SELECT /.test(statement)), engine);
    assert.ok(!/\bit's\b/.test(query.replace(/^--.*$/gm, "")), `${engine} leaves the quote unescaped`);
  }
  assert.match(tableStatisticsQuery("postgres", "", "t"), /schemaname = 'public' AND relname = 't'/);
  assert.match(tableStatisticsQuery("mysql", "", "t"), /table_schema = DATABASE\(\) AND table_name = 't'/);
  assert.match(tableStatisticsQuery("sqlserver", "sales", "o]x"), /OBJECT_ID\(N?'\[sales\]\.\[o\]\]x\]'\)/);
  assert.match(tableStatisticsQuery("clickhouse", "", "hits"), /database = currentDatabase\(\) AND table = 'hits'/);
  assert.equal(tableStatisticsQuery("sqlite", "main", "t"), null);
  assert.equal(tableStatisticsQuery("cassandra", "ks", "t"), null);
});
