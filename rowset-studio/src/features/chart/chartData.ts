// Turns a result set into chart-ready data: column kinds, aggregation, time
// buckets, grouping and the special shapes (histogram, box plot, heatmap,
// stock, range). Pure functions, so every engine's values go through the
// same code and the tests cover it without a browser.

export type ColumnKind = "number" | "time" | "category";
export type ChartType = "bar" | "line" | "area" | "scatter" | "bubble" | "pie" | "donut" | "histogram" | "boxplot" | "heatmap" | "candlestick" | "range";
export type SeriesType = "bar" | "line" | "area" | "scatter";
export type Aggregation = "none" | "sum" | "avg" | "min" | "max" | "count" | "countDistinct" | "median";
export type TimeBucket = "auto" | "none" | "minute" | "hour" | "day" | "week" | "month" | "quarter" | "year";
export type SortOrder = "x" | "value-desc" | "value-asc" | "none";
export type StackMode = "none" | "stacked" | "percent";

export interface SeriesConfig {
  column: string;
  agg: Aggregation;
  /** The series' own type in a bar, line or area chart (a combo chart). */
  type?: SeriesType;
  axis?: "left" | "right";
  color?: string;
  /** A name to show instead of the generated one ("Sum of revenue"). */
  name?: string;
  /** False when values can't be added up into "Other" (an average of averages). */
  foldable?: boolean;
}

export interface ChartConfig {
  type: ChartType;
  x: string | null;
  series: SeriesConfig[];
  groupBy: string | null;
  bucket: TimeBucket;
  sort: SortOrder;
  /** Keep the N largest categories and add the rest up as "Other". */
  limit: number | null;
  stack: StackMode;
  horizontal: boolean;
  smooth: boolean;
  labels: boolean;
  logScale: boolean;
  legend: boolean;
  zoom: boolean;
  /** Histogram bin count; 0 picks one from the data. */
  bins: number;
  /** Extra columns some types need: size (bubble), y (heatmap rows), open/high/low/close (stock), low/high (range). */
  roles: Partial<Record<"size" | "y" | "open" | "high" | "low" | "close", string>>;
  title: string;
}

export interface ChartInput {
  columns: string[];
  columnTypes?: string[];
  rows: unknown[][];
}

export const OTHER = "Other";
const NULL_LABEL = "(null)";

const NON_SCALAR = /\[\]|^(list|array|struct|map|union|json|jsonb|variant|object|tuple|nested|geometry|geography|point|blob|bytea|binary|varbinary|uuid|interval)\b|^(array|map|tuple|nested)\(/i;
const NUMBER_TYPE = /int|dec|numeric|number|float|double|real|money|serial|byte|long|short|ufixed|fixed/i;
const TIME_TYPE = /date|timestamp|^time(tz)?\s*with|^datetime|^smalldatetime|^timestamptz/i;
const NUMERIC_TEXT = /^[+-]?(\d+\.?\d*|\.\d+)(e[+-]?\d+)?$/i;
const ISO_DATE = /^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:[.,](\d+))?)?)?\s*(Z|[+-]\d{2}(?::?\d{2})?)?$/i;

/** A value as a number, or null when it is not one. Text that holds a number counts (DECIMAL and big integers arrive as text). */
export function toNumber(value: unknown): number | null {
  if (typeof value === "number") return Number.isFinite(value) ? value : null;
  if (typeof value === "bigint") return Number(value);
  if (typeof value === "boolean") return value ? 1 : 0;
  if (typeof value === "string") {
    const text = value.trim();
    if (!NUMERIC_TEXT.test(text)) return null;
    const number = Number(text);
    return Number.isFinite(number) ? number : null;
  }
  if (value && typeof value === "object") {
    const wrapped = (value as Record<string, unknown>).$numberDecimal ?? (value as Record<string, unknown>).$numberLong ?? (value as Record<string, unknown>).$numberInt ?? (value as Record<string, unknown>).$numberDouble;
    if (wrapped !== undefined) return toNumber(wrapped);
  }
  return null;
}

/** A date/time value as epoch milliseconds (UTC), or null. Values without a zone are read as UTC, so charts don't shift by the browser's zone. */
export function toTime(value: unknown): number | null {
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value.getTime();
  if (value && typeof value === "object" && "$date" in (value as Record<string, unknown>)) {
    const inner = (value as Record<string, unknown>).$date;
    if (typeof inner === "number") return inner;
    if (inner && typeof inner === "object" && "$numberLong" in (inner as Record<string, unknown>)) return Number((inner as Record<string, unknown>).$numberLong);
    return toTime(inner);
  }
  if (typeof value !== "string") return null;
  const match = ISO_DATE.exec(value.trim());
  if (!match) return null;
  const [, y, mo, d, h = "0", mi = "0", s = "0", frac = "", zone] = match;
  let ms = Date.UTC(Number(y), Number(mo) - 1, Number(d), Number(h), Number(mi), Number(s), Number((frac + "000").slice(0, 3)));
  if (Number.isNaN(ms)) return null;
  if (zone && zone.toUpperCase() !== "Z") {
    const sign = zone[0] === "-" ? -1 : 1;
    const digits = zone.slice(1).replace(":", "");
    const offset = Number(digits.slice(0, 2)) * 60 + Number(digits.slice(2, 4) || 0);
    ms -= sign * offset * 60000;
  }
  return ms;
}

/** How a column charts: numbers measure, times and categories go on an axis. The type name decides when there is one; otherwise the values do. */
export function columnKind(type: string | undefined, values: unknown[]): ColumnKind {
  const name = (type ?? "").trim();
  if (name) {
    if (NON_SCALAR.test(name) || /^bool/i.test(name) || /^bit$/i.test(name)) return "category";
    if (TIME_TYPE.test(name) && !/interval/i.test(name)) return "time";
    if (NUMBER_TYPE.test(name) && !/^(time|date)/i.test(name)) return "number";
    if (!/^(unknown|any|mixed)$/i.test(name)) {
      // Text columns can still hold dates (SQLite keeps them as TEXT).
      return sniff(values) === "time" ? "time" : "category";
    }
  }
  return sniff(values);
}

function sniff(values: unknown[]): ColumnKind {
  let seen = 0, numbers = 0, times = 0;
  for (const value of values) {
    if (value == null || value === "") continue;
    if (++seen > 500) break;
    if (typeof value === "number" || (typeof value === "string" && NUMERIC_TEXT.test(value.trim())) || (value && typeof value === "object" && toNumber(value) !== null)) numbers++;
    else if (toTime(value) !== null) times++;
  }
  if (!seen) return "category";
  if (numbers / seen >= 0.9) return "number";
  if (times / seen >= 0.9) return "time";
  return "category";
}

export function columnKinds(input: ChartInput): ColumnKind[] {
  return input.columns.map((_, index) => columnKind(input.columnTypes?.[index], input.rows.slice(0, 500).map(row => row[index])));
}

/** Text for a category: NULL and objects stay readable. */
export function categoryText(value: unknown): string {
  if (value == null) return NULL_LABEL;
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

const DAY = 86400000;
const bucketMs: Record<string, number> = { minute: 60000, hour: 3600000, day: DAY, week: 7 * DAY, month: 30 * DAY, quarter: 91 * DAY, year: 365 * DAY };

/** Picks a bucket so a time axis holds at most about 400 points. */
export function autoBucket(times: number[]): Exclude<TimeBucket, "auto"> {
  if (times.length < 2) return "none";
  let min = Infinity, max = -Infinity;
  const distinct = new Set<number>();
  for (const time of times) { if (time < min) min = time; if (time > max) max = time; if (distinct.size <= 400) distinct.add(time); }
  if (distinct.size <= 400) return "none";
  const span = max - min;
  for (const bucket of ["minute", "hour", "day", "week", "month", "quarter", "year"] as const) if (span / bucketMs[bucket] <= 400) return bucket;
  return "year";
}

/** The start of the bucket a time falls in, in UTC. Weeks start on Monday (ISO). */
export function bucketStart(time: number, bucket: Exclude<TimeBucket, "auto">): number {
  if (bucket === "none") return time;
  const date = new Date(time);
  const y = date.getUTCFullYear(), m = date.getUTCMonth(), d = date.getUTCDate();
  switch (bucket) {
    case "minute": return Math.floor(time / 60000) * 60000;
    case "hour": return Math.floor(time / 3600000) * 3600000;
    case "day": return Date.UTC(y, m, d);
    case "week": { const day = (date.getUTCDay() + 6) % 7; return Date.UTC(y, m, d - day); }
    case "month": return Date.UTC(y, m, 1);
    case "quarter": return Date.UTC(y, m - (m % 3), 1);
    case "year": return Date.UTC(y, 0, 1);
  }
}

export function aggregate(values: number[], agg: Aggregation, raw?: unknown[]): number | null {
  switch (agg) {
    case "count": return raw ? raw.filter(value => value != null).length : values.length;
    case "countDistinct": return new Set((raw ?? values).filter(value => value != null).map(value => typeof value === "object" ? JSON.stringify(value) : String(value))).size;
    default: break;
  }
  if (!values.length) return null;
  switch (agg) {
    case "none":
    case "sum": return values.reduce((total, value) => total + value, 0);
    case "avg": return values.reduce((total, value) => total + value, 0) / values.length;
    case "min": return values.reduce((low, value) => (value < low ? value : low), Infinity);
    case "max": return values.reduce((high, value) => (value > high ? value : high), -Infinity);
    case "median": return quantile([...values].sort((a, b) => a - b), 0.5);
  }
}

/** Linear-interpolated quantile of sorted numbers (the same rule as percentile_cont). */
export function quantile(sorted: number[], q: number): number {
  if (!sorted.length) return NaN;
  const position = (sorted.length - 1) * q;
  const low = Math.floor(position), high = Math.ceil(position);
  return sorted[low] + (sorted[high] - sorted[low]) * (position - low);
}

export const aggregationLabels: Record<Aggregation, string> = { none: "Value", sum: "Sum", avg: "Average", min: "Min", max: "Max", count: "Count", countDistinct: "Count distinct", median: "Median" };

export function seriesLabel(series: SeriesConfig): string {
  if (series.name) return series.name;
  if (series.agg === "none") return series.column;
  if (series.agg === "count") return series.column ? `Count of ${series.column}` : "Count";
  return `${aggregationLabels[series.agg]} of ${series.column}`;
}

export interface CartesianSeries {
  name: string;
  type: SeriesType;
  axis: "left" | "right";
  color?: string;
  /** One value per x entry (null = no value). */
  values: (number | null)[];
}

export type ChartModel =
  | { kind: "cartesian"; xKind: ColumnKind; xLabel: string; x: (string | number)[]; series: CartesianSeries[]; bucket: Exclude<TimeBucket, "auto"> }
  | { kind: "scatter"; xKind: ColumnKind; xLabel: string; yLabel: string; series: { name: string; points: [number | string, number, number?][] }[]; sizeLabel?: string; sizeRange?: [number, number] }
  | { kind: "pie"; slices: { name: string; value: number }[]; valueLabel: string }
  | { kind: "histogram"; series: { name: string; bins: { from: number; to: number; count: number }[] }[] }
  | { kind: "boxplot"; groups: string[]; series: { name: string; stats: ([number, number, number, number, number] | null)[]; outliers: [number, number][] }[] }
  | { kind: "heatmap"; xKind: ColumnKind; bucket: Exclude<TimeBucket, "auto">; x: (string | number)[]; y: string[]; cells: [number, number, number][]; min: number; max: number; xLabel: string; yLabel: string; valueLabel: string }
  | { kind: "candlestick"; xKind: ColumnKind; x: (string | number)[]; ohlc: [number, number, number, number][]; xLabel: string }
  | { kind: "range"; xKind: ColumnKind; x: (string | number)[]; low: (number | null)[]; high: (number | null)[]; mid?: { name: string; values: (number | null)[] }; xLabel: string; lowLabel: string; highLabel: string };

export interface ChartBuild {
  model: ChartModel | null;
  /** Why nothing can be drawn yet, in words for the user. */
  problem?: string;
  rowsUsed: number;
  /** Rows left out because a value could not be read as a number or time. */
  rowsSkipped: number;
  /** Categories folded into "Other" by the limit. */
  folded: number;
}

function indexOf(input: ChartInput, column: string | null | undefined) {
  return column ? input.columns.indexOf(column) : -1;
}

interface XKey { key: string | number; label: string | number }

function xReader(xIndex: number, kind: ColumnKind, bucket: Exclude<TimeBucket, "auto">): (row: unknown[]) => XKey | null {
  if (xIndex < 0) return () => ({ key: "", label: "" });
  if (kind === "time") return row => { const time = toTime(row[xIndex]); if (time === null) return null; const start = bucketStart(time, bucket); return { key: start, label: start }; };
  if (kind === "number") return row => { const number = toNumber(row[xIndex]); return number === null ? null : { key: number, label: number }; };
  return row => { const text = categoryText(row[xIndex]); return { key: text, label: text }; };
}

function resolvedBucket(input: ChartInput, config: ChartConfig, xIndex: number, kind: ColumnKind): Exclude<TimeBucket, "auto"> {
  if (kind !== "time") return "none";
  if (config.bucket !== "auto") return config.bucket;
  const times: number[] = [];
  for (const row of input.rows) { const time = toTime(row[xIndex]); if (time !== null) times.push(time); }
  return autoBucket(times);
}

/** Builds the model the option builder draws. */
export function buildChart(input: ChartInput, config: ChartConfig): ChartBuild {
  const empty = (problem: string): ChartBuild => ({ model: null, problem, rowsUsed: 0, rowsSkipped: 0, folded: 0 });
  if (!input.columns.length) return empty("This statement returned no columns to chart.");
  if (!input.rows.length) return empty("The result has no rows.");
  const kinds = columnKinds(input);
  const kindOf = (column: string | null | undefined) => { const index = indexOf(input, column); return index < 0 ? null : kinds[index]; };
  switch (config.type) {
    case "histogram": return histogram(input, config);
    case "boxplot": return boxplot(input, config, kinds);
    case "heatmap": return heatmap(input, config, kinds);
    case "candlestick": return candlestick(input, config, kinds);
    case "range": return range(input, config, kinds);
    case "scatter":
    case "bubble": return scatter(input, config, kindOf);
    default: return cartesian(input, config, kinds);
  }
}

function measured(input: ChartInput, config: ChartConfig) {
  return config.series.filter(series => series.agg === "count" || indexOf(input, series.column) >= 0);
}

function cartesian(input: ChartInput, config: ChartConfig, kinds: ColumnKind[]): ChartBuild {
  const xIndex = indexOf(input, config.x);
  const series = measured(input, config);
  if (!series.length) return { model: null, problem: "Choose a column to measure.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const xKind: ColumnKind = xIndex < 0 ? "category" : kinds[xIndex];
  const bucket = resolvedBucket(input, config, xIndex, xKind);
  const readX = xReader(xIndex, xKind, bucket);
  const groupIndex = indexOf(input, config.groupBy);
  const pie = config.type === "pie" || config.type === "donut";
  // key -> group -> series index -> collected numbers and raw values
  const cells = new Map<string | number, Map<string, { numbers: number[]; raw: unknown[] }[]>>();
  const order: (string | number)[] = [];
  const groups: string[] = [];
  const seenGroups = new Set<string>();
  let used = 0, skipped = 0;
  const seriesIndexes = series.map(item => indexOf(input, item.column));
  input.rows.forEach((row, rowNumber) => {
    let x = readX(row);
    if (xIndex < 0) x = { key: rowNumber + 1, label: rowNumber + 1 };
    if (!x) { skipped++; return; }
    const group = groupIndex >= 0 ? categoryText(row[groupIndex]) : "";
    if (!seenGroups.has(group)) { seenGroups.add(group); groups.push(group); }
    let byGroup = cells.get(x.key);
    if (!byGroup) { byGroup = new Map(); cells.set(x.key, byGroup); order.push(x.key); }
    let bucketCells = byGroup.get(group);
    if (!bucketCells) { bucketCells = series.map(() => ({ numbers: [], raw: [] })); byGroup.set(group, bucketCells); }
    let any = false;
    series.forEach((item, s) => {
      const index = seriesIndexes[s];
      const raw = index >= 0 ? row[index] : 1;
      bucketCells![s].raw.push(raw);
      const number = toNumber(raw);
      if (number !== null) { bucketCells![s].numbers.push(number); any = true; }
      else if (item.agg === "count" || item.agg === "countDistinct") any = true;
    });
    if (any) used++; else skipped++;
  });
  // Series split by a column come in name order, so a region keeps its color
  // and legend place from one chart to the next.
  groups.sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  let keys = order;
  if (xKind !== "category" && config.sort !== "value-desc" && config.sort !== "value-asc") keys = [...order].sort((a, b) => (a as number) - (b as number));
  const value = (key: string | number, group: string, s: number) => {
    const cell = cells.get(key)?.get(group)?.[s];
    if (!cell) return null;
    return aggregate(cell.numbers, series[s].agg, cell.raw);
  };
  const totalOf = (key: string | number) => groups.reduce((total, group) => total + series.reduce((sum, _, s) => sum + (value(key, group, s) ?? 0), 0), 0);
  if (config.sort === "value-desc" || config.sort === "value-asc" || (pie && config.sort !== "x" && config.sort !== "none")) {
    const direction = config.sort === "value-asc" ? 1 : -1;
    keys = [...keys].sort((a, b) => direction * (totalOf(a) - totalOf(b)));
  } else if (config.sort === "x" && xKind === "category") {
    keys = [...keys].sort((a, b) => String(a).localeCompare(String(b), undefined, { numeric: true }));
  }
  let folded = 0;
  let otherKey: string | null = null;
  if (config.limit && config.limit > 0 && keys.length > config.limit && xKind === "category") {
    const ranked = [...keys].sort((a, b) => totalOf(b) - totalOf(a));
    const kept = new Set(ranked.slice(0, config.limit));
    folded = keys.length - kept.size;
    keys = keys.filter(key => kept.has(key));
    otherKey = series.every(item => item.foldable !== false) ? OTHER : null;
  }
  const keptKeys = new Set(keys);
  const foldedKeys = otherKey ? order.filter(key => !keptKeys.has(key)) : [];
  const otherValue = (group: string, s: number) => {
    const numbers: number[] = [], raw: unknown[] = [];
    for (const key of foldedKeys) { const cell = cells.get(key)?.get(group)?.[s]; if (cell) { numbers.push(...cell.numbers); raw.push(...cell.raw); } }
    return raw.length ? aggregate(numbers, series[s].agg, raw) : null;
  };
  const x: (string | number)[] = otherKey ? [...keys, otherKey] : keys;
  const valueAt = (key: string | number, group: string, s: number) => (key === otherKey && otherKey ? otherValue(group, s) : value(key, group, s));
  if (pie) {
    const slices = x.map(key => ({ name: xKind === "time" ? new Date(key as number).toISOString().slice(0, 10) : String(key), value: groups.reduce((total, group) => total + (valueAt(key, group, 0) ?? 0), 0) })).filter(slice => slice.value !== 0);
    return { model: { kind: "pie", slices, valueLabel: seriesLabel(series[0]) }, rowsUsed: used, rowsSkipped: skipped, folded };
  }
  const defaultType: SeriesType = config.type === "line" ? "line" : config.type === "area" ? "area" : "bar";
  const out: CartesianSeries[] = [];
  for (const [s, item] of series.entries()) {
    for (const group of groups) {
      const name = groupIndex >= 0 ? (series.length > 1 ? `${group} · ${seriesLabel(item)}` : group) : seriesLabel(item);
      out.push({ name, type: item.type ?? defaultType, axis: item.axis ?? "left", color: groupIndex >= 0 ? undefined : item.color, values: x.map(key => valueAt(key, group, s)) });
    }
  }
  return { model: { kind: "cartesian", xKind: xIndex < 0 ? "number" : xKind, xLabel: config.x ?? "Row", x, series: out, bucket }, rowsUsed: used, rowsSkipped: skipped, folded };
}

function scatter(input: ChartInput, config: ChartConfig, kindOf: (column: string | null | undefined) => ColumnKind | null): ChartBuild {
  const xIndex = indexOf(input, config.x);
  const series = config.series.filter(item => indexOf(input, item.column) >= 0);
  if (xIndex < 0 || !series.length) return { model: null, problem: "Choose an X column and a Y column.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const xKind = kindOf(config.x) ?? "number";
  const sizeIndex = config.type === "bubble" ? indexOf(input, config.roles.size) : -1;
  if (config.type === "bubble" && sizeIndex < 0) return { model: null, problem: "Choose a column for the bubble size.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const groupIndex = indexOf(input, config.groupBy);
  const out = new Map<string, [number | string, number, number?][]>();
  let used = 0, skipped = 0, low = Infinity, high = -Infinity;
  for (const row of input.rows) {
    const x = xKind === "time" ? toTime(row[xIndex]) : xKind === "number" ? toNumber(row[xIndex]) : categoryText(row[xIndex]);
    if (x === null) { skipped++; continue; }
    let any = false;
    for (const item of series) {
      const y = toNumber(row[indexOf(input, item.column)]);
      if (y === null) continue;
      const name = groupIndex >= 0 ? (series.length > 1 ? `${categoryText(row[groupIndex])} · ${item.column}` : categoryText(row[groupIndex])) : item.column;
      let points = out.get(name);
      if (!points) { points = []; out.set(name, points); }
      if (sizeIndex >= 0) {
        const size = toNumber(row[sizeIndex]);
        if (size === null) continue;
        if (size < low) low = size;
        if (size > high) high = size;
        points.push([x, y, size]);
      } else points.push([x, y]);
      any = true;
    }
    if (any) used++; else skipped++;
  }
  return {
    model: { kind: "scatter", xKind, xLabel: config.x ?? "", yLabel: series.map(item => item.column).join(", "), series: [...out].map(([name, points]) => ({ name, points })), sizeLabel: sizeIndex >= 0 ? config.roles.size : undefined, sizeRange: sizeIndex >= 0 ? [low, high] : undefined },
    rowsUsed: used, rowsSkipped: skipped, folded: 0,
  };
}

/** Bin edges at round numbers: Sturges' rule unless a count is given. */
export function binEdges(values: number[], requested: number): number[] {
  let min = Infinity, max = -Infinity;
  for (const value of values) { if (value < min) min = value; if (value > max) max = value; }
  if (!values.length) return [];
  if (min === max) return [min - 0.5, max + 0.5];
  const count = requested > 0 ? requested : Math.min(60, Math.max(5, Math.ceil(Math.log2(values.length) + 1)));
  const raw = (max - min) / count;
  const magnitude = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map(factor => factor * magnitude).find(candidate => candidate >= raw) ?? raw;
  const start = Math.floor(min / step) * step;
  const edges: number[] = [];
  for (let edge = start; edge <= max + step * 1e-9; edge += step) edges.push(Number(edge.toPrecision(12)));
  if (edges[edges.length - 1] <= max) edges.push(Number((edges[edges.length - 1] + step).toPrecision(12)));
  return edges;
}

function histogram(input: ChartInput, config: ChartConfig): ChartBuild {
  const columns = config.series.filter(item => indexOf(input, item.column) >= 0);
  if (!columns.length) return { model: null, problem: "Choose a numeric column for the histogram.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const groupIndex = indexOf(input, config.groupBy);
  const sets = new Map<string, number[]>();
  let skipped = 0;
  for (const row of input.rows) {
    for (const item of columns) {
      const value = toNumber(row[indexOf(input, item.column)]);
      if (value === null) { skipped++; continue; }
      const name = groupIndex >= 0 ? `${categoryText(row[groupIndex])}${columns.length > 1 ? ` · ${item.column}` : ""}` : item.column;
      let set = sets.get(name);
      if (!set) { set = []; sets.set(name, set); }
      set.push(value);
    }
  }
  const all = [...sets.values()].flat();
  const edges = binEdges(all, config.bins);
  const series = [...sets].map(([name, values]) => {
    const counts = new Array(Math.max(0, edges.length - 1)).fill(0);
    for (const value of values) {
      let bin = edges.findIndex((edge, index) => index < edges.length - 1 && value >= edge && value < edges[index + 1]);
      if (bin < 0) bin = counts.length - 1;
      counts[bin]++;
    }
    return { name, bins: counts.map((count, index) => ({ from: edges[index], to: edges[index + 1], count })) };
  });
  return { model: { kind: "histogram", series }, rowsUsed: all.length, rowsSkipped: skipped, folded: 0 };
}

/** Five-number summary with Tukey's 1.5 IQR whiskers. */
export function boxStats(values: number[]): { stats: [number, number, number, number, number]; outliers: number[] } | null {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const q1 = quantile(sorted, 0.25), median = quantile(sorted, 0.5), q3 = quantile(sorted, 0.75);
  const reach = 1.5 * (q3 - q1);
  const inside = sorted.filter(value => value >= q1 - reach && value <= q3 + reach);
  return { stats: [inside[0], q1, median, q3, inside[inside.length - 1]], outliers: sorted.filter(value => value < q1 - reach || value > q3 + reach) };
}

function boxplot(input: ChartInput, config: ChartConfig, kinds: ColumnKind[]): ChartBuild {
  const columns = config.series.filter(item => indexOf(input, item.column) >= 0);
  if (!columns.length) return { model: null, problem: "Choose a numeric column for the box plot.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const xIndex = indexOf(input, config.x);
  const readX = xIndex >= 0 ? xReader(xIndex, kinds[xIndex], resolvedBucket(input, config, xIndex, kinds[xIndex])) : () => ({ key: "All rows", label: "All rows" });
  const groups: (string | number)[] = [];
  const values = new Map<string | number, number[][]>();
  let used = 0, skipped = 0;
  for (const row of input.rows) {
    const x = readX(row);
    if (!x) { skipped++; continue; }
    let sets = values.get(x.key);
    if (!sets) { sets = columns.map(() => []); values.set(x.key, sets); groups.push(x.key); }
    let any = false;
    columns.forEach((item, s) => { const value = toNumber(row[indexOf(input, item.column)]); if (value !== null) { sets![s].push(value); any = true; } });
    if (any) used++; else skipped++;
  }
  const xKind = xIndex >= 0 ? kinds[xIndex] : "category";
  const ordered = xKind === "category" ? groups : [...groups].sort((a, b) => (a as number) - (b as number));
  const label = (key: string | number) => (xKind === "time" ? new Date(key as number).toISOString().slice(0, 10) : String(key));
  return {
    model: {
      kind: "boxplot",
      groups: ordered.map(label),
      series: columns.map((item, s) => {
        const outliers: [number, number][] = [];
        const stats = ordered.map((key, index) => { const summary = boxStats(values.get(key)![s]); summary?.outliers.forEach(value => outliers.push([index, value])); return summary?.stats ?? null; });
        return { name: item.column, stats, outliers };
      }),
    },
    rowsUsed: used, rowsSkipped: skipped, folded: 0,
  };
}

function heatmap(input: ChartInput, config: ChartConfig, kinds: ColumnKind[]): ChartBuild {
  const xIndex = indexOf(input, config.x), yIndex = indexOf(input, config.roles.y);
  const measure = config.series[0];
  if (xIndex < 0 || yIndex < 0 || !measure) return { model: null, problem: "Choose X, Y and a value column for the heatmap.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const valueIndex = indexOf(input, measure.column);
  const xKind = kinds[xIndex];
  const heatBucket = resolvedBucket(input, config, xIndex, xKind);
  const readX = xReader(xIndex, xKind, heatBucket);
  const xs: (string | number)[] = [], ys: string[] = [];
  const cells = new Map<string, { numbers: number[]; raw: unknown[] }>();
  let used = 0, skipped = 0;
  for (const row of input.rows) {
    const x = readX(row);
    if (!x) { skipped++; continue; }
    const y = categoryText(row[yIndex]);
    const raw = valueIndex >= 0 ? row[valueIndex] : 1;
    const number = toNumber(raw);
    if (number === null && measure.agg !== "count" && measure.agg !== "countDistinct") { skipped++; continue; }
    if (!xs.includes(x.key)) xs.push(x.key);
    if (!ys.includes(y)) ys.push(y);
    const key = `${x.key}\u0000${y}`;
    let cell = cells.get(key);
    if (!cell) { cell = { numbers: [], raw: [] }; cells.set(key, cell); }
    cell.raw.push(raw);
    if (number !== null) cell.numbers.push(number);
    used++;
  }
  const xOrder = xKind === "category" ? xs : [...xs].sort((a, b) => (a as number) - (b as number));
  const yOrder = [...ys].sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  const out: [number, number, number][] = [];
  let min = Infinity, max = -Infinity;
  for (const [key, cell] of cells) {
    const [xKey, y] = key.split("\u0000");
    const xi = xOrder.findIndex(candidate => String(candidate) === xKey);
    const value = aggregate(cell.numbers, measure.agg === "none" ? "sum" : measure.agg, cell.raw);
    if (value === null) continue;
    if (value < min) min = value;
    if (value > max) max = value;
    out.push([xi, yOrder.indexOf(y), value]);
  }
  return { model: { kind: "heatmap", xKind, bucket: heatBucket, x: xOrder, y: yOrder, cells: out, min, max, xLabel: config.x ?? "", yLabel: config.roles.y ?? "", valueLabel: seriesLabel({ ...measure, agg: measure.agg === "none" ? "sum" : measure.agg }) }, rowsUsed: used, rowsSkipped: skipped, folded: 0 };
}

function candlestick(input: ChartInput, config: ChartConfig, kinds: ColumnKind[]): ChartBuild {
  const xIndex = indexOf(input, config.x);
  const roles = (["open", "high", "low", "close"] as const).map(role => indexOf(input, config.roles[role]));
  if (xIndex < 0 || roles.some(index => index < 0)) return { model: null, problem: "Choose X and the open, high, low and close columns.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const xKind = kinds[xIndex];
  const bucket = resolvedBucket(input, config, xIndex, xKind);
  const readX = xReader(xIndex, xKind, bucket);
  // Several rows in one bucket become one candle: first open, max high, min low, last close.
  const candles = new Map<string | number, [number, number, number, number]>();
  const order: (string | number)[] = [];
  let used = 0, skipped = 0;
  for (const row of input.rows) {
    const x = readX(row);
    const [open, high, low, close] = roles.map(index => toNumber(row[index]));
    if (!x || open === null || high === null || low === null || close === null) { skipped++; continue; }
    const current = candles.get(x.key);
    if (!current) { candles.set(x.key, [open, close, low, high]); order.push(x.key); }
    else candles.set(x.key, [current[0], close, Math.min(current[2], low), Math.max(current[3], high)]);
    used++;
  }
  const keys = xKind === "category" ? order : [...order].sort((a, b) => (a as number) - (b as number));
  return { model: { kind: "candlestick", xKind, x: keys, ohlc: keys.map(key => candles.get(key)!), xLabel: config.x ?? "" }, rowsUsed: used, rowsSkipped: skipped, folded: 0 };
}

function range(input: ChartInput, config: ChartConfig, kinds: ColumnKind[]): ChartBuild {
  const xIndex = indexOf(input, config.x), lowIndex = indexOf(input, config.roles.low), highIndex = indexOf(input, config.roles.high);
  if (xIndex < 0 || lowIndex < 0 || highIndex < 0) return { model: null, problem: "Choose X and the low and high columns.", rowsUsed: 0, rowsSkipped: 0, folded: 0 };
  const xKind = kinds[xIndex];
  const readX = xReader(xIndex, xKind, resolvedBucket(input, config, xIndex, xKind));
  const mid = config.series.find(item => indexOf(input, item.column) >= 0);
  const midIndex = mid ? indexOf(input, mid.column) : -1;
  const lows = new Map<string | number, number[]>(), highs = new Map<string | number, number[]>(), mids = new Map<string | number, number[]>();
  const order: (string | number)[] = [];
  let used = 0, skipped = 0;
  for (const row of input.rows) {
    const x = readX(row);
    const low = toNumber(row[lowIndex]), high = toNumber(row[highIndex]);
    if (!x || low === null || high === null) { skipped++; continue; }
    if (!lows.has(x.key)) { lows.set(x.key, []); highs.set(x.key, []); mids.set(x.key, []); order.push(x.key); }
    lows.get(x.key)!.push(low);
    highs.get(x.key)!.push(high);
    if (midIndex >= 0) { const value = toNumber(row[midIndex]); if (value !== null) mids.get(x.key)!.push(value); }
    used++;
  }
  const keys = xKind === "category" ? order : [...order].sort((a, b) => (a as number) - (b as number));
  return {
    model: {
      kind: "range", xKind, x: keys, xLabel: config.x ?? "",
      low: keys.map(key => aggregate(lows.get(key)!, "min")), high: keys.map(key => aggregate(highs.get(key)!, "max")),
      mid: mid ? { name: seriesLabel({ ...mid, agg: mid.agg === "none" ? "avg" : mid.agg }), values: keys.map(key => aggregate(mids.get(key)!, mid.agg === "none" ? "avg" : mid.agg)) } : undefined,
      lowLabel: config.roles.low!, highLabel: config.roles.high!,
    },
    rowsUsed: used, rowsSkipped: skipped, folded: 0,
  };
}

export function defaultConfig(): ChartConfig {
  return { type: "bar", x: null, series: [], groupBy: null, bucket: "auto", sort: "x", limit: null, stack: "none", horizontal: false, smooth: false, labels: false, logScale: false, legend: true, zoom: true, bins: 0, roles: {}, title: "" };
}

/**
 * The chart a result most likely wants, the way a person would pick it:
 * a time column and numbers make a line over time, a category and numbers
 * make bars (summed when categories repeat), two numbers make a scatter,
 * and a single number column makes a histogram.
 */
export function suggestChart(input: ChartInput): ChartConfig {
  const config = defaultConfig();
  const kinds = columnKinds(input);
  const numbers = input.columns.filter((_, index) => kinds[index] === "number");
  const times = input.columns.filter((_, index) => kinds[index] === "time");
  const categories = input.columns.filter((_, index) => kinds[index] === "category");
  const idLike = (column: string) => /(^|_)(id|key|pk|uuid)$/i.test(column) || /^(id|#)$/i.test(column);
  const measures = numbers.filter(column => !idLike(column) && !/(^|_)(year|month|day|hour|week|quarter)$/i.test(column));
  const distinctCount = (column: string) => new Set(input.rows.map(row => categoryText(row[input.columns.indexOf(column)]))).size;
  const repeats = (column: string) => distinctCount(column) < input.rows.length;
  const pick = (list: string[], count: number) => list.slice(0, count);
  if (times.length && (measures.length || numbers.length)) {
    const x = times[0];
    const ys = pick(measures.length ? measures : numbers, 4);
    const repeated = repeats(x);
    config.type = "line";
    config.x = x;
    config.series = ys.map(column => ({ column, agg: repeated ? "sum" : "none" }));
    // A low-cardinality category next to the time column becomes the series split, one line each.
    const split = categories.find(column => { const count = distinctCount(column); return count > 1 && count <= 12; });
    if (repeated && split && ys.length === 1) config.groupBy = split;
    return config;
  }
  const yearLike = numbers.find(column => /(^|_)(year|month|day|hour|week|quarter)$/i.test(column));
  if ((categories.length || yearLike) && (measures.length || numbers.length)) {
    const x = categories.find(column => !idLike(column)) ?? yearLike ?? categories[0];
    const ys = pick((measures.length ? measures : numbers).filter(column => column !== x), 4);
    const repeated = repeats(x);
    config.type = "bar";
    config.x = x;
    config.series = ys.length ? ys.map(column => ({ column, agg: repeated ? "sum" : "none" })) : [{ column: "", agg: "count" }];
    config.sort = distinctCount(x) > 12 && kinds[input.columns.indexOf(x)] === "category" ? "value-desc" : "x";
    if (config.sort === "value-desc" && distinctCount(x) > 30) config.limit = 25;
    return config;
  }
  if (measures.length >= 2 || (numbers.length >= 2 && !measures.length)) {
    const list = measures.length >= 2 ? measures : numbers;
    config.type = "scatter";
    config.x = list[0];
    config.series = [{ column: list[1], agg: "none" }];
    return config;
  }
  if (numbers.length >= 1) {
    config.type = "histogram";
    config.series = [{ column: (measures[0] ?? numbers[0]), agg: "none" }];
    return config;
  }
  if (categories.length) {
    config.type = "bar";
    config.x = categories[0];
    config.series = [{ column: "", agg: "count" }];
    config.sort = "value-desc";
    if (distinctCount(categories[0]) > 30) config.limit = 25;
  }
  return config;
}

/** Drops settings that name columns this result no longer has, so a saved chart survives a changed query. */
export function reconcileConfig(config: ChartConfig, input: ChartInput): ChartConfig | null {
  const has = (column: string | null | undefined) => !column || input.columns.includes(column);
  if (!has(config.x) || !has(config.groupBy)) return null;
  if (config.series.some(series => series.agg !== "count" && !has(series.column))) return null;
  if (Object.values(config.roles).some(column => !has(column))) return null;
  return config;
}

/**
 * Switches the chart type and fills in what the new type needs, keeping what
 * the user chose where it still makes sense (a bar chart's X and measures
 * carry over to a line chart; a stock chart finds its open/high/low/close).
 */
export function adaptConfig(config: ChartConfig, type: ChartType, input: ChartInput): ChartConfig {
  const kinds = columnKinds(input);
  const of = (kind: ColumnKind) => input.columns.filter((_, index) => kinds[index] === kind);
  const numbers = of("number"), times = of("time"), categories = of("category");
  const named = (pattern: RegExp, fallback?: string) => numbers.find(column => pattern.test(column)) ?? fallback;
  const next: ChartConfig = { ...config, type, roles: { ...config.roles } };
  const firstMeasure = config.series.find(series => series.column && numbers.includes(series.column))?.column ?? numbers.find(column => column !== config.x) ?? numbers[0];
  const xKind = config.x ? kinds[input.columns.indexOf(config.x)] : null;
  switch (type) {
    case "scatter":
    case "bubble": {
      const x = xKind === "number" || xKind === "time" ? config.x! : numbers.find(column => column !== firstMeasure) ?? times[0] ?? config.x;
      const y = config.series.find(series => series.column && numbers.includes(series.column) && series.column !== x)?.column ?? numbers.find(column => column !== x);
      next.x = x ?? null;
      next.series = y ? [{ column: y, agg: "none" }] : [];
      if (type === "bubble" && (!next.roles.size || !numbers.includes(next.roles.size))) next.roles.size = numbers.find(column => column !== x && column !== y) ?? y;
      break;
    }
    case "histogram":
      next.series = firstMeasure ? [{ column: firstMeasure, agg: "none" }] : [];
      break;
    case "boxplot":
      next.x = config.x && xKind !== "number" ? config.x : categories[0] ?? null;
      next.series = firstMeasure ? [{ column: firstMeasure, agg: "none" }] : [];
      break;
    case "heatmap": {
      // Time reads left to right: a time column takes X and a category takes Y,
      // whichever the previous chart had on X.
      const candidates = [config.x, config.groupBy, config.roles.y, ...times, ...categories].filter((column, index, list): column is string => !!column && list.indexOf(column) === index && !numbers.includes(column));
      const kindOf = (column: string) => kinds[input.columns.indexOf(column)];
      const x = candidates.find(column => kindOf(column) === "time") ?? candidates[0] ?? null;
      next.x = x;
      next.roles.y = candidates.find(column => column !== x && kindOf(column) === "category") ?? candidates.find(column => column !== x);
      next.series = [{ column: firstMeasure ?? "", agg: firstMeasure ? (config.series[0]?.agg && config.series[0].agg !== "none" ? config.series[0].agg : "sum") : "count" }];
      break;
    }
    case "candlestick":
      next.x = xKind === "time" || xKind === "category" ? config.x : times[0] ?? categories[0] ?? null;
      next.roles.open = named(/open/i, numbers[0]);
      next.roles.high = named(/high|max/i, numbers[1]);
      next.roles.low = named(/low|min/i, numbers[2]);
      next.roles.close = named(/close|last/i, numbers[3]);
      break;
    case "range":
      next.x = config.x ?? times[0] ?? categories[0] ?? null;
      next.roles.low = named(/low|min|lower/i, numbers[0]);
      next.roles.high = named(/high|max|upper/i, numbers[1]);
      next.series = numbers.filter(column => column !== next.roles.low && column !== next.roles.high && column !== next.x).slice(0, 1).map(column => ({ column, agg: "avg" }));
      break;
    case "pie":
    case "donut":
      if (!config.x || xKind !== "category") next.x = categories[0] ?? config.x;
      next.series = config.series.length ? [{ ...config.series[0], agg: config.series[0].agg === "none" ? "sum" : config.series[0].agg, type: undefined, axis: undefined }] : [{ column: firstMeasure ?? "", agg: firstMeasure ? "sum" : "count" }];
      if (config.sort === "x") next.sort = "value-desc";
      break;
    default: {
      // Bar, line, area: one measure per series, summed where X repeats.
      if (!config.x) next.x = (type === "bar" ? categories[0] : times[0]) ?? times[0] ?? categories[0] ?? null;
      if (!config.series.length || config.type === "histogram" || config.type === "scatter" || config.type === "bubble") {
        const repeated = next.x ? new Set(input.rows.map(row => categoryText(row[input.columns.indexOf(next.x!)]))).size < input.rows.length : false;
        next.series = firstMeasure ? [{ column: firstMeasure, agg: repeated ? "sum" : "none" }] : [{ column: "", agg: "count" }];
      }
      next.series = next.series.map(series => ({ ...series, type: undefined }));
    }
  }
  return next;
}
