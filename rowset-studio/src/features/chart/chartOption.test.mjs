import { test } from "node:test";
import assert from "node:assert/strict";
import { buildChart, defaultConfig, suggestChart } from "./chartData.ts";
import { chartCSV, chartOption, formatNumber, formatTime } from "./chartOption.ts";

const sales = {
  columns: ["region", "revenue", "cost"],
  columnTypes: ["VARCHAR", "DOUBLE", "DOUBLE"],
  rows: [["EMEA", 10, 4], ["APAC", 20, 9], ["AMER", 30, 12], ["EMEA", 5, 1]],
};
const config = (patch) => ({ ...defaultConfig(), ...patch });
const build = (input, cfg) => { const b = buildChart(input, cfg); assert.ok(b.model, b.problem); return b.model; };

test("formats numbers and times", () => {
  assert.equal(formatNumber(1234567, true), "1.2M");
  assert.equal(formatNumber(0.5), "0.5");
  assert.equal(formatTime(Date.UTC(2026, 2, 1), "month"), "2026-03");
  assert.equal(formatTime(Date.UTC(2026, 2, 1, 4, 5), "hour"), "2026-03-01 04:05");
});

test("bar option draws category axis, one series per measure, dual axis", () => {
  const cfg = config({ type: "bar", x: "region", series: [{ column: "revenue", agg: "sum" }, { column: "cost", agg: "sum", type: "line", axis: "right" }] });
  const option = chartOption(build(sales, cfg), cfg, { dark: false });
  assert.equal(option.xAxis[0]?.type ?? option.xAxis.type, "category");
  assert.equal(option.series.length, 2);
  assert.equal(option.series[0].type, "bar");
  assert.equal(option.series[1].type, "line");
  assert.equal(option.series[1].yAxisIndex, 1);
  assert.deepEqual(option.series[0].data, [30, 20, 15]);
});

test("stacked to 100% turns values into shares", () => {
  const cfg = config({ type: "bar", x: "region", stack: "percent", series: [{ column: "revenue", agg: "sum" }, { column: "cost", agg: "sum" }] });
  const option = chartOption(build(sales, cfg), cfg, { dark: false });
  const [a, b] = option.series;
  a.data.forEach((value, index) => assert.ok(Math.abs(value + b.data[index] - 100) < 1e-9));
  assert.ok(a.stack && a.stack === b.stack);
});

test("horizontal swaps the axes", () => {
  const cfg = config({ type: "bar", x: "region", horizontal: true, series: [{ column: "revenue", agg: "sum" }] });
  const option = chartOption(build(sales, cfg), cfg, { dark: true });
  const y = Array.isArray(option.yAxis) ? option.yAxis[0] : option.yAxis;
  assert.equal(y.type, "category");
});

test("every chart type yields an option with series", () => {
  const prices = {
    columns: ["day", "open", "high", "low", "close", "volume", "sector"],
    columnTypes: ["DATE", "DOUBLE", "DOUBLE", "DOUBLE", "DOUBLE", "BIGINT", "VARCHAR"],
    rows: Array.from({ length: 30 }, (_, i) => [`2026-01-${String(i + 1).padStart(2, "0")}`, 10 + i, 12 + i, 9 + i, 11 + i, 100 * i, i % 2 ? "a" : "b"]),
  };
  const configs = [
    { type: "line", x: "day", series: [{ column: "close", agg: "none" }] },
    { type: "area", x: "day", series: [{ column: "close", agg: "none" }], stack: "stacked", groupBy: "sector" },
    { type: "scatter", x: "open", series: [{ column: "close", agg: "none" }], groupBy: "sector" },
    { type: "bubble", x: "open", series: [{ column: "close", agg: "none" }], roles: { size: "volume" } },
    { type: "pie", x: "sector", series: [{ column: "volume", agg: "sum" }] },
    { type: "donut", x: "sector", series: [{ column: "volume", agg: "sum" }] },
    { type: "histogram", x: null, series: [{ column: "close", agg: "none" }] },
    { type: "boxplot", x: "sector", series: [{ column: "close", agg: "none" }] },
    { type: "heatmap", x: "day", groupBy: "sector", roles: { y: "sector" }, series: [{ column: "volume", agg: "sum" }] },
    { type: "candlestick", x: "day", series: [], roles: { open: "open", high: "high", low: "low", close: "close" } },
    { type: "range", x: "day", series: [{ column: "close", agg: "avg" }], roles: { low: "low", high: "high" } },
  ];
  for (const patch of configs) {
    const cfg = config({ ...patch, roles: { ...defaultConfig().roles, ...patch.roles } });
    const option = chartOption(build(prices, cfg), cfg, { dark: false });
    assert.ok(Array.isArray(option.series) && option.series.length > 0, patch.type);
    assert.doesNotThrow(() => JSON.stringify(option), patch.type);
    assert.ok(chartCSV(build(prices, cfg)).split("\n").length > 2, patch.type);
  }
});

test("chart CSV escapes quotes and formulas", () => {
  const input = { columns: ["name", "n"], columnTypes: ["TEXT", "INTEGER"], rows: [['=HYPERLINK("x")', 1], ["plain, text", 2]] };
  const cfg = suggestChart(input);
  const csv = chartCSV(build(input, { ...cfg, type: "bar", x: "name", series: [{ column: "n", agg: "sum" }] }));
  assert.match(csv, /"'=HYPERLINK\(""x""\)"/);
  assert.match(csv, /"plain, text",2/);
});
