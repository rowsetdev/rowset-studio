// Turns a chart model into an ECharts option. Kept free of ECharts imports so
// it runs in the unit tests; the view hands the option to the library.
import type { ChartConfig, ChartModel, TimeBucket } from "./chartData.ts";

export const palette = ["#3b82f6", "#f59e0b", "#10b981", "#ef4444", "#8b5cf6", "#06b6d4", "#ec4899", "#84cc16", "#f97316", "#64748b", "#14b8a6", "#a855f7"];

export interface ChartTheme {
  dark: boolean;
}

const compact = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const precise = new Intl.NumberFormat("en-US", { maximumFractionDigits: 2 });

export function formatNumber(value: unknown, short = false): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return value == null ? "—" : String(value);
  if (short && Math.abs(value) >= 10000) return compact.format(value);
  return precise.format(value);
}

const pad = (n: number) => String(n).padStart(2, "0");

/** A UTC time as text, as precise as its bucket. */
export function formatTime(ms: number, bucket: Exclude<TimeBucket, "auto"> | "auto" = "none"): string {
  const d = new Date(ms);
  const date = `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
  switch (bucket) {
    case "year": return String(d.getUTCFullYear());
    case "quarter": return `${d.getUTCFullYear()} Q${Math.floor(d.getUTCMonth() / 3) + 1}`;
    case "month": return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}`;
    case "week":
    case "day": return date;
    case "hour":
    case "minute": return `${date} ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}`;
    default: return d.getUTCHours() || d.getUTCMinutes() || d.getUTCSeconds() ? `${date} ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}:${pad(d.getUTCSeconds())}` : date;
  }
}

function colors(theme: ChartTheme) {
  return theme.dark
    ? { text: "#cbd5e1", muted: "#94a3b8", line: "#334155", split: "#1e293b", tooltip: "#0f172a", tooltipBorder: "#334155" }
    : { text: "#334155", muted: "#64748b", line: "#cbd5e1", split: "#eef2f7", tooltip: "#ffffff", tooltipBorder: "#e2e8f0" };
}

type Option = Record<string, unknown>;

function base(config: ChartConfig, theme: ChartTheme, seriesCount: number): Option {
  const c = colors(theme);
  return {
    animationDuration: 300,
    useUTC: true,
    backgroundColor: "transparent",
    color: palette,
    textStyle: { fontFamily: "Inter, ui-sans-serif, system-ui, sans-serif", color: c.text },
    title: config.title ? { text: config.title, left: "center", top: 4, textStyle: { fontSize: 14, fontWeight: 600, color: c.text } } : undefined,
    legend: config.legend && seriesCount > 1 ? { type: "scroll", top: config.title ? 28 : 4, textStyle: { color: c.text }, pageTextStyle: { color: c.muted } } : { show: false },
    tooltip: { backgroundColor: c.tooltip, borderColor: c.tooltipBorder, textStyle: { color: c.text, fontSize: 12 }, confine: true },
    grid: { left: 16, right: 24, top: (config.title ? 28 : 8) + (config.legend && seriesCount > 1 ? 28 : 8), bottom: config.zoom ? 48 : 16, containLabel: true },
  };
}

function axisStyle(theme: ChartTheme) {
  const c = colors(theme);
  return { axisLine: { lineStyle: { color: c.line } }, axisTick: { lineStyle: { color: c.line } }, axisLabel: { color: c.muted, hideOverlap: true }, splitLine: { lineStyle: { color: c.split } }, nameTextStyle: { color: c.muted } };
}

// Time axes read in the chart's own terms (months, then days), in UTC like the data.
const timeLabels = { year: "{yyyy}", month: "{MMM} {yyyy}", day: "{MMM} {d}", hour: "{HH}:{mm}", minute: "{HH}:{mm}", second: "{HH}:{mm}:{ss}", millisecond: "{HH}:{mm}:{ss}" };

// A zoom slider helps once there are more points than fit; a handful of bars don't need one.
function zoom(config: ChartConfig, horizontal: boolean, theme: ChartTheme, points = Infinity): Option[] | undefined {
  if (!config.zoom || points <= 24) return undefined;
  const c = colors(theme);
  const axis = horizontal ? { yAxisIndex: 0 } : { xAxisIndex: 0 };
  return [{ type: "inside", ...axis, filterMode: "none" }, { type: "slider", ...axis, height: 18, bottom: 8, borderColor: c.line, textStyle: { color: c.muted }, filterMode: "none", ...(horizontal ? { width: 18, right: 4, height: undefined, bottom: undefined } : {}) }];
}

function valueAxis(config: ChartConfig, theme: ChartTheme, extra: Option = {}): Option {
  const percent = config.stack === "percent";
  return {
    type: config.logScale && !percent ? "log" : "value",
    scale: false,
    ...axisStyle(theme),
    axisLabel: { ...axisStyle(theme).axisLabel, formatter: (value: number) => (percent ? `${value}%` : formatNumber(value, true)) },
    ...(percent ? { max: 100, min: 0 } : {}),
    ...extra,
  };
}

/** Builds the option for a model; config adds the user's appearance choices. */
export function chartOption(model: ChartModel, config: ChartConfig, theme: ChartTheme): Option {
  const option = kindOption(model, config, theme);
  // Without a slider the room kept for it under the plot goes back to the plot.
  const grid = option.grid as { bottom?: number } | undefined;
  if (!option.dataZoom && grid?.bottom === 48) option.grid = { ...grid, bottom: 16 };
  return option;
}

function kindOption(model: ChartModel, config: ChartConfig, theme: ChartTheme): Option {
  switch (model.kind) {
    case "cartesian": return cartesianOption(model, config, theme);
    case "scatter": return scatterOption(model, config, theme);
    case "pie": return pieOption(model, config, theme);
    case "histogram": return histogramOption(model, config, theme);
    case "boxplot": return boxplotOption(model, config, theme);
    case "heatmap": return heatmapOption(model, config, theme);
    case "candlestick": return candlestickOption(model, config, theme);
    case "range": return rangeOption(model, config, theme);
  }
}

function cartesianOption(model: Extract<ChartModel, { kind: "cartesian" }>, config: ChartConfig, theme: ChartTheme): Option {
  const horizontal = config.horizontal;
  const anyBar = model.series.some(series => series.type === "bar");
  // Bars want one slot per category; a time axis with bars still works, but
  // numbers on a bar chart (years, ids) read better as categories.
  const xType = model.xKind === "time" && !(anyBar && model.x.length <= 60) ? "time" : model.xKind === "number" && !anyBar ? "value" : "category";
  const categoryLabels = model.x.map(value => (model.xKind === "time" ? formatTime(value as number, model.bucket) : String(value)));
  const percent = config.stack === "percent";
  const totals = percent ? model.x.map((_, index) => model.series.reduce((sum, series) => sum + Math.abs(series.values[index] ?? 0), 0)) : [];
  const right = model.series.some(series => series.axis === "right");
  const many = model.x.length > 2000;
  const series = model.series.map((item, seriesIndex) => {
    const values = item.values.map((value, index) => (percent ? (value == null || !totals[index] ? null : (Math.abs(value) / totals[index]) * 100) : value));
    const data = xType === "category" ? values : model.x.map((x, index) => [x, values[index]]);
    const type = item.type === "area" ? "line" : item.type;
    const stack = config.stack !== "none" && item.type !== "scatter" ? `${item.axis}-${type}` : undefined;
    return {
      name: item.name,
      type,
      data: horizontal && xType !== "category" ? (data as unknown[][]).map(([x, y]) => [y, x]) : data,
      yAxisIndex: horizontal ? undefined : item.axis === "right" ? 1 : 0,
      xAxisIndex: horizontal ? (item.axis === "right" ? 1 : 0) : undefined,
      stack,
      smooth: type === "line" ? config.smooth : undefined,
      showSymbol: type === "line" ? model.x.length <= 60 : undefined,
      symbolSize: type === "scatter" ? 8 : undefined,
      sampling: type === "line" && many ? "lttb" : undefined,
      large: type === "bar" && many ? true : undefined,
      areaStyle: item.type === "area" ? { opacity: config.stack !== "none" ? 0.75 : 0.25 } : undefined,
      itemStyle: { color: item.color, borderRadius: type === "bar" && !stack ? (horizontal ? [0, 3, 3, 0] : [3, 3, 0, 0]) : undefined },
      emphasis: { focus: "series" },
      label: config.labels ? { show: true, position: type === "bar" ? (stack ? "inside" : horizontal ? "right" : "top") : "top", fontSize: 10, formatter: (p: { value: unknown }) => { const v = Array.isArray(p.value) ? p.value[horizontal ? 0 : 1] : p.value; return v == null ? "" : percent ? `${formatNumber(v)}%` : formatNumber(v, true); } } : undefined,
      barMaxWidth: 48,
      connectNulls: false,
      z: seriesIndex,
    };
  });
  const categoryAxis = { type: xType, data: xType === "category" ? categoryLabels : undefined, name: config.x && !horizontal ? model.xLabel : undefined, nameLocation: "middle", nameGap: 28, ...axisStyle(theme), axisLabel: { ...axisStyle(theme).axisLabel, formatter: xType === "time" ? timeLabels : xType === "value" ? (v: number) => formatNumber(v, true) : undefined }, boundaryGap: xType === "category" ? anyBar : false, splitLine: { show: false } };
  const valueAxes = [valueAxis(config, theme)];
  if (right) valueAxes.push(valueAxis(config, theme, { splitLine: { show: false }, position: horizontal ? "top" : "right" }));
  return {
    ...base(config, theme, series.length),
    tooltip: { ...(base(config, theme, series.length).tooltip as Option), trigger: "axis", axisPointer: { type: anyBar ? "shadow" : "line" }, valueFormatter: (value: unknown) => (percent ? `${formatNumber(value)}%` : formatNumber(value)) },
    xAxis: horizontal ? valueAxes : categoryAxis,
    yAxis: horizontal ? { ...categoryAxis, inverse: xType === "category" } : valueAxes,
    dataZoom: zoom(config, horizontal, theme, model.x.length),
    series,
  };
}

function scatterOption(model: Extract<ChartModel, { kind: "scatter" }>, config: ChartConfig, theme: ChartTheme): Option {
  const [low, high] = model.sizeRange ?? [0, 1];
  // Bubbles shrink as they multiply, so thousands of them still show their spread.
  const points = model.series.reduce((sum, series) => sum + series.points.length, 0);
  const largest = points > 1000 ? 16 : points > 200 ? 26 : 40;
  const size = (value: number) => (high === low ? Math.min(18, largest) : 4 + ((value - low) / (high - low)) * largest);
  const xType = model.xKind === "time" ? "time" : model.xKind === "number" ? "value" : "category";
  const many = model.series.reduce((sum, series) => sum + series.points.length, 0) > 5000;
  return {
    ...base(config, theme, model.series.length),
    tooltip: {
      ...(base(config, theme, model.series.length).tooltip as Option), trigger: "item",
      formatter: (p: { seriesName: string; value: (number | string)[]; marker: string }) => `${p.marker}${p.seriesName}<br/>${model.xLabel}: <b>${model.xKind === "time" ? formatTime(Number(p.value[0])) : formatNumber(p.value[0])}</b><br/>${model.yLabel}: <b>${formatNumber(p.value[1])}</b>${model.sizeLabel ? `<br/>${model.sizeLabel}: <b>${formatNumber(p.value[2])}</b>` : ""}`,
    },
    xAxis: { type: xType, name: model.xLabel, nameLocation: "middle", nameGap: 28, scale: true, ...axisStyle(theme), axisLabel: { ...axisStyle(theme).axisLabel, formatter: xType === "value" ? (v: number) => formatNumber(v, true) : xType === "time" ? timeLabels : undefined } },
    yAxis: valueAxis(config, theme, { scale: !config.logScale, name: model.yLabel, nameLocation: "middle", nameGap: 44 }),
    dataZoom: config.zoom ? [{ type: "inside", xAxisIndex: 0, filterMode: "none" }, { type: "inside", yAxisIndex: 0, filterMode: "none" }, { type: "slider", xAxisIndex: 0, height: 18, bottom: 8, filterMode: "none" }] : undefined,
    series: model.series.map(series => ({
      name: series.name, type: "scatter", data: series.points, large: many, largeThreshold: 5000,
      symbolSize: model.sizeRange ? (value: number[]) => size(value[2]) : many ? 4 : 8,
      itemStyle: { opacity: model.sizeRange ? 0.6 : 0.8 }, emphasis: { focus: "series" },
      label: config.labels ? { show: true, position: "top", fontSize: 10, formatter: (p: { value: number[] }) => formatNumber(p.value[1], true) } : undefined,
    })),
  };
}

function pieOption(model: Extract<ChartModel, { kind: "pie" }>, config: ChartConfig, theme: ChartTheme): Option {
  const c = colors(theme);
  const donut = config.type === "donut";
  return {
    ...base(config, theme, model.slices.length),
    legend: config.legend ? { type: "scroll", orient: "vertical", right: 8, top: "middle", textStyle: { color: c.text }, pageTextStyle: { color: c.muted } } : { show: false },
    tooltip: { ...(base(config, theme, 1).tooltip as Option), trigger: "item", formatter: (p: { name: string; value: number; percent: number; marker: string }) => `${p.marker}${p.name}<br/>${model.valueLabel}: <b>${formatNumber(p.value)}</b> (${formatNumber(p.percent)}%)` },
    series: [{
      name: model.valueLabel, type: "pie", radius: donut ? ["42%", "70%"] : [0, "70%"], center: [config.legend ? "42%" : "50%", "54%"],
      data: model.slices, avoidLabelOverlap: true,
      itemStyle: { borderColor: theme.dark ? "#0f172a" : "#ffffff", borderWidth: 1, borderRadius: donut ? 4 : 0 },
      label: { color: c.text, formatter: config.labels ? "{b}: {d}%" : "{b}" , show: model.slices.length <= 24 || config.labels },
      labelLine: { lineStyle: { color: c.line } },
      emphasis: { scaleSize: 6 },
    }],
  };
}

function histogramOption(model: Extract<ChartModel, { kind: "histogram" }>, config: ChartConfig, theme: ChartTheme): Option {
  const bins = model.series[0]?.bins ?? [];
  const labels = bins.map(bin => `${formatNumber(bin.from, true)} – ${formatNumber(bin.to, true)}`);
  const overlay = model.series.length > 1;
  return {
    ...base(config, theme, model.series.length),
    tooltip: { ...(base(config, theme, model.series.length).tooltip as Option), trigger: "axis", axisPointer: { type: "shadow" } },
    xAxis: { type: "category", data: labels, name: overlay ? undefined : model.series[0]?.name, nameLocation: "middle", nameGap: 28, ...axisStyle(theme), splitLine: { show: false } },
    yAxis: valueAxis({ ...config, stack: "none" }, theme, { name: "Rows", nameLocation: "middle", nameGap: 44, minInterval: 1 }),
    dataZoom: zoom(config, false, theme, Math.max(0, ...model.series.map(series => series.bins.length))),
    series: model.series.map(series => ({
      name: series.name, type: "bar", data: series.bins.map(bin => bin.count), barGap: overlay ? "-100%" : undefined, barCategoryGap: "4%",
      itemStyle: { opacity: overlay ? 0.55 : 0.9 }, emphasis: { focus: "series" },
      label: config.labels ? { show: true, position: "top", fontSize: 10 } : undefined,
    })),
  };
}

function boxplotOption(model: Extract<ChartModel, { kind: "boxplot" }>, config: ChartConfig, theme: ChartTheme): Option {
  const names = ["Min", "Q1", "Median", "Q3", "Max"];
  return {
    ...base(config, theme, model.series.length),
    tooltip: {
      ...(base(config, theme, model.series.length).tooltip as Option), trigger: "item",
      formatter: (p: { seriesType: string; seriesName: string; name: string; value: number[]; marker: string }) => p.seriesType === "boxplot"
        ? `${p.marker}${p.seriesName} · ${p.name}<br/>${p.value.slice(1).map((v, i) => `${names[i]}: <b>${formatNumber(v)}</b>`).join("<br/>")}`
        : `${p.marker}${p.seriesName} outlier: <b>${formatNumber(p.value[1])}</b>`,
    },
    xAxis: { type: "category", data: model.groups, name: config.x ?? undefined, nameLocation: "middle", nameGap: 28, ...axisStyle(theme), splitLine: { show: false } },
    yAxis: valueAxis({ ...config, stack: "none" }, theme, { scale: true }),
    dataZoom: zoom(config, false, theme, model.groups.length),
    series: model.series.flatMap((series, index) => [
      { name: series.name, type: "boxplot", data: series.stats.map(stat => stat ?? [NaN, NaN, NaN, NaN, NaN]), itemStyle: { color: theme.dark ? "#1e293b" : "#eff6ff", borderColor: palette[index % palette.length] } },
      { name: series.name, type: "scatter", data: series.outliers, symbolSize: 5, itemStyle: { color: palette[index % palette.length], opacity: 0.7 } },
    ]),
  };
}

function heatmapOption(model: Extract<ChartModel, { kind: "heatmap" }>, config: ChartConfig, theme: ChartTheme): Option {
  const c = colors(theme);
  const xLabels = model.x.map(value => (model.xKind === "time" ? formatTime(value as number, model.bucket) : String(value)));
  const top = (base(config, theme, 1).grid as { top: number }).top + 18;
  return {
    ...base(config, theme, 1),
    tooltip: { ...(base(config, theme, 1).tooltip as Option), trigger: "item", formatter: (p: { value: [number, number, number] }) => `${model.xLabel}: <b>${xLabels[p.value[0]]}</b><br/>${model.yLabel}: <b>${model.y[p.value[1]]}</b><br/>${model.valueLabel}: <b>${formatNumber(p.value[2])}</b>` },
    grid: { ...(base(config, theme, 1).grid as Option), top, right: 112, bottom: config.zoom ? 48 : 16 },
    xAxis: { type: "category", data: xLabels, name: model.xLabel, nameLocation: "middle", nameGap: 28, ...axisStyle(theme), splitArea: { show: false }, splitLine: { show: false } },
    yAxis: { type: "category", data: model.y, name: model.yLabel, ...axisStyle(theme), splitLine: { show: false } },
    visualMap: { min: Number.isFinite(model.min) ? model.min : 0, max: Number.isFinite(model.max) ? model.max : 1, calculable: true, orient: "vertical", right: 8, top: "middle", itemHeight: 160, textStyle: { color: c.muted }, formatter: (v: number) => formatNumber(v, true), inRange: { color: theme.dark ? ["#172554", "#1d4ed8", "#60a5fa", "#fde68a"] : ["#eff6ff", "#93c5fd", "#2563eb", "#1e3a8a"] } },
    dataZoom: zoom(config, false, theme, model.x.length),
    series: [{ name: model.valueLabel, type: "heatmap", data: model.cells, label: { show: config.labels, fontSize: 10, formatter: (p: { value: number[] }) => formatNumber(p.value[2], true) }, emphasis: { itemStyle: { borderColor: c.text, borderWidth: 1 } }, progressive: 5000 }],
  };
}

function candlestickOption(model: Extract<ChartModel, { kind: "candlestick" }>, config: ChartConfig, theme: ChartTheme): Option {
  const labels = model.x.map(value => (model.xKind === "time" ? formatTime(value as number) : String(value)));
  const up = "#10b981", down = "#ef4444";
  return {
    ...base(config, theme, 1),
    tooltip: { ...(base(config, theme, 1).tooltip as Option), trigger: "axis", axisPointer: { type: "cross" }, formatter: (items: { name: string; value: number[] }[]) => { const p = items[0]; if (!p) return ""; const [, open, close, low, high] = p.value; return `<b>${p.name}</b><br/>Open: <b>${formatNumber(open)}</b><br/>High: <b>${formatNumber(high)}</b><br/>Low: <b>${formatNumber(low)}</b><br/>Close: <b>${formatNumber(close)}</b>`; } },
    xAxis: { type: "category", data: labels, name: model.xLabel, nameLocation: "middle", nameGap: 28, ...axisStyle(theme), boundaryGap: true, splitLine: { show: false } },
    yAxis: valueAxis({ ...config, stack: "none" }, theme, { scale: true }),
    dataZoom: zoom(config, false, theme, model.x.length),
    series: [{ name: "Price", type: "candlestick", data: model.ohlc, itemStyle: { color: up, color0: down, borderColor: up, borderColor0: down } }],
  };
}

function rangeOption(model: Extract<ChartModel, { kind: "range" }>, config: ChartConfig, theme: ChartTheme): Option {
  const time = model.xKind === "time";
  const pairs = (values: (number | null)[]) => (time ? model.x.map((x, index) => [x, values[index]]) : values);
  const span = model.high.map((high, index) => (high == null || model.low[index] == null ? null : high - (model.low[index] as number)));
  const labels = model.x.map(value => String(value));
  return {
    ...base(config, theme, model.mid ? 2 : 1),
    legend: { show: false },
    tooltip: {
      ...(base(config, theme, 1).tooltip as Option), trigger: "axis",
      formatter: (items: { dataIndex: number }[]) => { const i = items[0]?.dataIndex ?? 0; const x = model.x[i]; return `<b>${time ? formatTime(x as number) : x}</b><br/>${model.highLabel}: <b>${formatNumber(model.high[i])}</b><br/>${model.lowLabel}: <b>${formatNumber(model.low[i])}</b>${model.mid ? `<br/>${model.mid.name}: <b>${formatNumber(model.mid.values[i])}</b>` : ""}`; },
    },
    xAxis: { type: time ? "time" : model.xKind === "number" ? "value" : "category", data: time || model.xKind === "number" ? undefined : labels, name: model.xLabel, nameLocation: "middle", nameGap: 28, ...axisStyle(theme), axisLabel: { ...axisStyle(theme).axisLabel, formatter: time ? timeLabels : undefined }, boundaryGap: false, splitLine: { show: false } },
    yAxis: valueAxis({ ...config, stack: "none", logScale: false }, theme, { scale: true }),
    dataZoom: zoom(config, false, theme, model.x.length),
    series: [
      { name: model.lowLabel, type: "line", data: pairs(model.low), stack: "band", lineStyle: { opacity: 0 }, symbol: "none", smooth: config.smooth },
      { name: `${model.lowLabel} – ${model.highLabel}`, type: "line", data: pairs(span), stack: "band", lineStyle: { opacity: 0 }, symbol: "none", areaStyle: { color: palette[0], opacity: 0.25 }, smooth: config.smooth },
      ...(model.mid ? [{ name: model.mid.name, type: "line", data: pairs(model.mid.values), symbol: "none", smooth: config.smooth, lineStyle: { width: 2, color: palette[0] }, itemStyle: { color: palette[0] } }] : []),
    ],
  };
}

/** The chart's numbers as CSV, the way they are drawn (after aggregation). */
export function chartCSV(model: ChartModel): string {
  // Text that a spreadsheet would run as a formula is escaped, as in the grid's CSV export.
  const cell = (value: unknown) => {
    let text = value == null ? "" : String(value);
    if (typeof value === "string" && /^[\t\r\n ]*[=+@-]/.test(text)) text = "'" + text;
    return /[",\n\r]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
  };
  const rows: unknown[][] = [];
  switch (model.kind) {
    case "cartesian":
      rows.push([model.xLabel, ...model.series.map(series => series.name)]);
      model.x.forEach((x, index) => rows.push([model.xKind === "time" ? formatTime(x as number, model.bucket) : x, ...model.series.map(series => series.values[index])]));
      break;
    case "scatter":
      rows.push(["series", model.xLabel, model.yLabel, ...(model.sizeLabel ? [model.sizeLabel] : [])]);
      model.series.forEach(series => series.points.forEach(point => rows.push([series.name, model.xKind === "time" ? formatTime(point[0] as number) : point[0], ...point.slice(1)])));
      break;
    case "pie":
      rows.push(["name", model.valueLabel]);
      model.slices.forEach(slice => rows.push([slice.name, slice.value]));
      break;
    case "histogram":
      rows.push(["series", "from", "to", "count"]);
      model.series.forEach(series => series.bins.forEach(bin => rows.push([series.name, bin.from, bin.to, bin.count])));
      break;
    case "boxplot":
      rows.push(["series", "group", "min", "q1", "median", "q3", "max"]);
      model.series.forEach(series => series.stats.forEach((stat, index) => rows.push([series.name, model.groups[index], ...(stat ?? [])])));
      break;
    case "heatmap":
      rows.push([model.xLabel, model.yLabel, model.valueLabel]);
      model.cells.forEach(([x, y, v]) => rows.push([model.xKind === "time" ? formatTime(model.x[x] as number) : model.x[x], model.y[y], v]));
      break;
    case "candlestick":
      rows.push([model.xLabel, "open", "high", "low", "close"]);
      model.x.forEach((x, index) => { const [open, close, low, high] = model.ohlc[index]; rows.push([model.xKind === "time" ? formatTime(x as number) : x, open, high, low, close]); });
      break;
    case "range":
      rows.push([model.xLabel, model.lowLabel, model.highLabel, ...(model.mid ? [model.mid.name] : [])]);
      model.x.forEach((x, index) => rows.push([model.xKind === "time" ? formatTime(x as number) : x, model.low[index], model.high[index], ...(model.mid ? [model.mid.values[index]] : [])]));
      break;
  }
  return rows.map(row => row.map(cell).join(",")).join("\n") + "\n";
}
