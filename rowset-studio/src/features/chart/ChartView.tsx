// Draws a query result as a chart. Loaded on demand, so the grid and the rest
// of Studio don't carry the chart library until someone opens a chart.
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import * as echarts from "echarts/core";
import { BarChart, BoxplotChart, CandlestickChart, HeatmapChart, LineChart, PieChart, ScatterChart } from "echarts/charts";
import { DataZoomComponent, GridComponent, LegendComponent, TitleComponent, TooltipComponent, VisualMapComponent } from "echarts/components";
import { CanvasRenderer, SVGRenderer } from "echarts/renderers";
import { LabelLayout } from "echarts/features";
import { Icon, type IconName } from "../../components/Icon";
import { Select } from "../../components/ui";
import type { QueryResult } from "../editor/api";
import { adaptConfig, aggregationLabels, autoBucket, buildChart, columnKinds, reconcileConfig, suggestChart, toTime, type Aggregation, type ChartConfig, type ChartType, type ColumnKind, type SeriesConfig, type SeriesType, type SortOrder, type StackMode, type TimeBucket } from "./chartData";
import { chartCSV, chartOption, palette } from "./chartOption";
import { aggregatedConfig, aggregateQuery, chartDialect, timeSpanQuery, type AggregateQuery } from "./chartSql";
import { chartKey, loadChart, saveChart } from "./chartStore";
import { documentRows } from "./chartDocuments";

echarts.use([BarChart, LineChart, ScatterChart, PieChart, BoxplotChart, HeatmapChart, CandlestickChart, GridComponent, TooltipComponent, LegendComponent, TitleComponent, DataZoomComponent, VisualMapComponent, CanvasRenderer, SVGRenderer, LabelLayout]);

export interface ChartSource {
  /** The statement behind the result, so the chart can aggregate the full result in the database. */
  sql?: string;
  run?: (sql: string, signal: AbortSignal) => Promise<QueryResult>;
}

const types: { type: ChartType; label: string; icon: IconName }[] = [
  { type: "bar", label: "Bar", icon: "chart" },
  { type: "line", label: "Line", icon: "chart-line" },
  { type: "area", label: "Area", icon: "chart-area" },
  { type: "scatter", label: "Scatter", icon: "chart-scatter" },
  { type: "bubble", label: "Bubble", icon: "chart-bubble" },
  { type: "pie", label: "Pie", icon: "chart-pie" },
  { type: "donut", label: "Donut", icon: "chart-donut" },
  { type: "histogram", label: "Histogram", icon: "chart-histogram" },
  { type: "boxplot", label: "Box plot", icon: "chart-boxplot" },
  { type: "heatmap", label: "Heatmap", icon: "chart-heatmap" },
  { type: "candlestick", label: "Stock (OHLC)", icon: "chart-candlestick" },
  { type: "range", label: "Range area", icon: "chart-range" },
];

const engineNames: Record<string, string> = { duckdb: "DuckDB", postgres: "PostgreSQL", cockroachdb: "CockroachDB", sqlite: "SQLite", mysql: "MySQL", mariadb: "MariaDB", mssql: "SQL Server", sqlserver: "SQL Server", clickhouse: "ClickHouse" };
const kindMarks: Record<ColumnKind, string> = { number: "#", time: "◷", category: "Aa" };
const fieldBase = "h-7 min-w-0 rounded border border-slate-200 bg-white px-1.5 text-xs text-slate-700 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200";
const field = `${fieldBase} w-full`;
const button = "flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 text-xs font-medium text-slate-600 transition hover:bg-slate-50 hover:text-slate-900 disabled:cursor-not-allowed disabled:opacity-40 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800";

// "done" keeps the config it was computed for: while the next query runs
// (refreshing), the chart stays drawn from that pair, never from the new
// settings over the old groups.
type DbState = { status: "idle" } | { status: "running" } | { status: "done"; result: QueryResult; query: AggregateQuery; config: ChartConfig; ms: number; bucket: Exclude<TimeBucket, "auto">; refreshing?: boolean } | { status: "error"; message: string; sql?: string };

function useDarkMode() {
  const [dark, setDark] = useState(() => document.documentElement.classList.contains("dark"));
  useEffect(() => {
    const observer = new MutationObserver(() => setDark(document.documentElement.classList.contains("dark")));
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => observer.disconnect();
  }, []);
  return dark;
}

function download(name: string, blob: Blob) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// What the database query depends on; appearance (labels, stacking, sort,
// top N, title) is applied to the groups it returned, without a new query.
function dataKey(config: ChartConfig) {
  return JSON.stringify([config.type, config.x, config.series.map(series => [series.column, series.agg]), config.groupBy, config.bucket, config.roles]);
}

// Studio's content policy keeps fetch() off data: URLs, so the PNG is decoded here.
function dataURLBlob(url: string): Blob {
  const [head, body] = url.split(",", 2);
  const bytes = Uint8Array.from(atob(body), char => char.charCodeAt(0));
  return new Blob([bytes], { type: head.match(/^data:([^;]+)/)?.[1] ?? "image/png" });
}

function bucketForSpan(low: number, high: number, distinct: number): Exclude<TimeBucket, "auto"> {
  if (distinct <= 400) return "none";
  return autoBucket([low, high, ...Array.from({ length: 401 }, (_, i) => low + ((high - low) * i) / 400)]);
}

export default function ChartView({ result: raw, engine, source, filtered, onSplit, split }: { result: QueryResult; engine?: string; source?: ChartSource; filtered?: boolean; split?: boolean; onSplit?: (split: boolean) => void }) {
  const dark = useDarkMode();
  // Document engines return one column of documents; the chart sees their fields.
  const result = useMemo(() => documentRows(raw) ?? raw, [raw]);
  const storageKey = useMemo(() => chartKey(engine ?? "", source?.sql ?? `columns:${result.columns.join(",")}`), [engine, source?.sql, result.columns]);
  const kinds = useMemo(() => columnKinds(result), [result]);
  const stored = useMemo(() => loadChart(storageKey), [storageKey]);
  const [config, setConfig] = useState<ChartConfig>(() => (stored && reconcileConfig(stored.config, result)) || suggestChart(result));
  const dialect = chartDialect(engine);
  const canAggregate = !!(source?.sql && source.run && dialect);
  const eligibility = useMemo(() => (filtered ? { reason: "The grid filters apply to the loaded rows only; clear them to chart the full result." } : canAggregate ? aggregateQuery(source!.sql!, engine, config, config.x ? kinds[result.columns.indexOf(config.x)] : null, "none") : { reason: "This result has no statement to aggregate in the database." }), [filtered, canAggregate, source, engine, config, kinds, result.columns]);
  const eligible = !("reason" in eligibility);
  // A result the row limit cut short charts wrong on its loaded rows alone,
  // so it charts the full result when it can, unless the user chose otherwise.
  const [mode, setMode] = useState<"loaded" | "database">(() => stored?.source ?? (result.truncated && canAggregate ? "database" : "loaded"));
  // Beside the grid the chart needs the room, so settings start closed there.
  const [settingsOpen, setSettingsOpen] = useState(() => stored?.layout !== "split");
  const [db, setDb] = useState<DbState>({ status: "idle" });
  const [showSql, setShowSql] = useState(false);
  const [notice, setNotice] = useState("");
  const useDatabase = mode === "database" && eligible;

  useEffect(() => { saveChart(storageKey, { config, source: mode, layout: split ? "split" : "chart" }); }, [storageKey, config, mode, split]);
  useEffect(() => { if (stored?.layout === "split" && onSplit && !split) onSplit(true); }, []);

  const queryKey = dataKey(config);
  const configRef = useRef(config);
  configRef.current = config;
  useEffect(() => {
    if (!useDatabase || !source?.run || !source.sql) { setDb({ status: "idle" }); return; }
    const config = configRef.current;
    const controller = new AbortController();
    setDb(current => (current.status === "done" ? { ...current, refreshing: true } : { status: "running" }));
    const timer = window.setTimeout(async () => {
      const started = performance.now();
      try {
        const xKind = config.x ? kinds[result.columns.indexOf(config.x)] : null;
        let bucket: Exclude<TimeBucket, "auto"> = "none";
        if (xKind === "time" && config.x) {
          if (config.bucket !== "auto") bucket = config.bucket;
          else {
            const spanSql = timeSpanQuery(source.sql!, engine, config.x);
            const span = spanSql ? await source.run!(spanSql, controller.signal) : null;
            const [low, high, distinct] = span?.rows[0] ?? [];
            const lowMs = toTime(low), highMs = toTime(high);
            bucket = lowMs !== null && highMs !== null ? bucketForSpan(lowMs, highMs, Number(distinct)) : "none";
          }
        }
        const query = aggregateQuery(source.sql!, engine, config, xKind, bucket);
        if ("reason" in query) { setDb({ status: "error", message: query.reason }); return; }
        try {
          const aggregated = await source.run!(query.sql, controller.signal);
          if (!controller.signal.aborted) setDb({ status: "done", result: aggregated, query, config, ms: Math.round(performance.now() - started), bucket });
        } catch (error) {
          if (!controller.signal.aborted) setDb({ status: "error", message: error instanceof Error ? error.message : String(error), sql: query.sql });
        }
      } catch (error) {
        if (!controller.signal.aborted) setDb({ status: "error", message: error instanceof Error ? error.message : String(error) });
      }
    }, 250);
    return () => { window.clearTimeout(timer); controller.abort(); };
  }, [useDatabase, source, engine, queryKey, kinds, result.columns]);

  const built = useMemo(() => {
    if (useDatabase && db.status === "done") return buildChart(db.result, { ...aggregatedConfig(dataKey(db.config) === queryKey ? config : db.config, db.query), bucket: db.bucket });
    return buildChart(result, config);
  }, [useDatabase, db, result, config, queryKey]);
  const drawnConfig = useDatabase && db.status === "done" && dataKey(db.config) !== queryKey ? db.config : config;
  const option = useMemo(() => (built.model ? chartOption(built.model, drawnConfig, { dark }) : null), [built, drawnConfig, dark]);

  const container = useRef<HTMLDivElement>(null);
  const chart = useRef<echarts.ECharts | null>(null);
  useEffect(() => {
    if (!container.current) return;
    const instance = echarts.init(container.current, undefined, { renderer: "canvas" });
    chart.current = instance;
    const observer = new ResizeObserver(() => instance.resize());
    observer.observe(container.current);
    return () => { observer.disconnect(); instance.dispose(); chart.current = null; };
  }, []);
  useEffect(() => {
    if (!chart.current) return;
    if (option) chart.current.setOption(option, { notMerge: true, lazyUpdate: true });
    else chart.current.clear();
  }, [option]);

  const update = useCallback((patch: Partial<ChartConfig>) => setConfig(current => ({ ...current, ...patch })), []);
  const setType = (type: ChartType) => setConfig(current => adaptConfig(current, type, result));
  const flash = (text: string) => { setNotice(text); window.setTimeout(() => setNotice(""), 2500); };
  const fileName = (config.title || "chart").replace(/[^\w.-]+/g, "-").replace(/^-+|-+$/g, "").toLowerCase() || "chart";
  const background = dark ? "#020617" : "#ffffff";

  function exportPNG() {
    if (!chart.current) return;
    download(`${fileName}.png`, dataURLBlob(chart.current.getDataURL({ type: "png", pixelRatio: 2, backgroundColor: background })));
  }
  function exportSVG() {
    if (!option || !container.current) return;
    const ssr = echarts.init(null as unknown as HTMLElement, undefined, { renderer: "svg", ssr: true, width: container.current.clientWidth || 960, height: container.current.clientHeight || 540 });
    ssr.setOption({ ...option, animation: false, backgroundColor: background });
    const svg = ssr.renderToSVGString();
    ssr.dispose();
    download(`${fileName}.svg`, new Blob([svg], { type: "image/svg+xml" }));
  }
  async function copyImage() {
    if (!chart.current) return;
    try {
      const blob = dataURLBlob(chart.current.getDataURL({ type: "png", pixelRatio: 2, backgroundColor: background }));
      await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
      flash("Chart copied as an image");
    } catch {
      flash("This browser didn't allow copying the image; use PNG instead");
    }
  }
  function exportCSV() {
    if (built.model) download(`${fileName}-data.csv`, new Blob([chartCSV(built.model)], { type: "text/csv;charset=utf-8" }));
  }

  const engineName = engineNames[(engine ?? "").toLowerCase()] ?? "the database";
  const status = (() => {
    if (useDatabase) {
      if (db.status === "running" || (db.status === "done" && (db.refreshing || dataKey(db.config) !== queryKey))) return `Aggregating the full result in ${engineName}…`;
      if (db.status === "done") return `Full result aggregated in ${engineName}: ${db.result.rowCount.toLocaleString()} group${db.result.rowCount === 1 ? "" : "s"} in ${db.ms.toLocaleString()} ms${db.bucket !== "none" ? `, by ${db.bucket}` : ""}${db.result.truncated ? ". The row limit cut the groups short" : ""}${built.folded ? `; ${built.folded.toLocaleString()} more in Other` : ""}`;
      return "";
    }
    const parts = mode === "database" && "reason" in eligibility ? [eligibility.reason] : [];
    parts.push(`${built.rowsUsed.toLocaleString()} of ${result.rows.length.toLocaleString()} loaded row${result.rows.length === 1 ? "" : "s"} charted`);
    if (built.rowsSkipped) parts.push(`${built.rowsSkipped.toLocaleString()} without a readable value`);
    if (built.folded) parts.push(`${built.folded.toLocaleString()} more categor${built.folded === 1 ? "y" : "ies"} in ${config.series.every(series => series.foldable !== false) ? "Other" : "no bar"}`);
    return parts.join(" · ");
  })();

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex min-h-9 flex-wrap items-center gap-1.5 border-b border-slate-200 px-2 py-1 dark:border-slate-800">
        <div role="radiogroup" aria-label="Chart type" className="flex flex-wrap items-center gap-0.5 rounded-md border border-slate-200 p-0.5 dark:border-slate-800">
          {types.map(item => (
            <button key={item.type} type="button" role="radio" aria-checked={config.type === item.type} aria-label={item.label} title={item.label} onClick={() => setType(item.type)}
              className={`flex h-6 w-6 items-center justify-center rounded transition ${config.type === item.type ? "bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900" : "text-slate-500 hover:bg-slate-100 hover:text-slate-900 dark:hover:bg-slate-800 dark:hover:text-slate-100"}`}>
              <Icon name={item.icon} size={14} />
            </button>
          ))}
        </div>
        <span className="h-4 w-px bg-slate-200 dark:bg-slate-800" />
        <label className="flex items-center gap-1 text-xs text-slate-500" title={canAggregate ? ("reason" in eligibility ? eligibility.reason : `Run a GROUP BY over the whole result in ${engineName}, not only the rows loaded in the grid`) : "Only SQL engines can aggregate the full result"}>
          Data
          <Select size="sm" aria-label="Chart data" className="w-44" value={useDatabase ? "database" : "loaded"} onChange={event => setMode(event.target.value as "loaded" | "database")}>
            <option value="loaded">Loaded rows ({result.rows.length.toLocaleString()})</option>
            <option value="database" disabled={!eligible}>Full result in {engineName}</option>
          </Select>
        </label>
        <button type="button" className={button} onClick={() => setConfig(suggestChart(result))} title="Pick the chart again from the columns">
          <Icon name="wand" size={12} /> Auto
        </button>
        <div className="ml-auto flex items-center gap-1">
          {notice && <span role="status" className="text-xs text-emerald-600 dark:text-emerald-400">{notice}</span>}
          {onSplit && (
            <button type="button" className={`${button} ${split ? "border-sky-200 bg-sky-50 text-sky-800 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300" : ""}`} aria-pressed={!!split} onClick={() => { if (!split) setSettingsOpen(false); onSplit(!split); }} title="Show the grid beside the chart">
              <Icon name="split" size={12} /> Split
            </button>
          )}
          <ExportMenu disabled={!built.model} onPNG={exportPNG} onSVG={exportSVG} onCopy={copyImage} onCSV={exportCSV} />
          <button type="button" className={`${button} ${settingsOpen ? "bg-slate-100 dark:bg-slate-800" : ""}`} aria-pressed={settingsOpen} onClick={() => setSettingsOpen(open => !open)} title="Chart settings">
            <Icon name="columns" size={12} /> Settings
          </button>
        </div>
      </div>
      <div className="flex min-h-0 flex-1">
        <div className="relative flex min-w-0 flex-1 flex-col">
          <div ref={container} role="img" aria-label={built.model ? `${types.find(item => item.type === config.type)?.label} chart. ${status}` : "No chart"} className="min-h-0 flex-1" data-testid="chart-canvas" />
          {!built.model && (
            <div className="pointer-events-none absolute inset-0 flex items-center justify-center p-6 text-center text-sm text-slate-500">
              {useDatabase && db.status === "running" ? "Aggregating…" : built.problem ?? "Nothing to chart."}
            </div>
          )}
          {useDatabase && db.status === "error" && (
            <div role="alert" className="mx-2 mb-1 rounded border border-rose-200 bg-rose-50 px-2 py-1 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
              {db.message} <button type="button" className="ml-1 font-medium underline" onClick={() => setMode("loaded")}>Chart the loaded rows</button>
            </div>
          )}
          <div className="flex min-h-7 flex-wrap items-center gap-2 border-t border-slate-200 px-2 py-1 text-[11px] text-slate-500 dark:border-slate-800">
            <span data-testid="chart-status">{status}</span>
            {!useDatabase && result.truncated && eligible && (
              <button type="button" className="font-medium text-sky-700 underline dark:text-sky-300" onClick={() => setMode("database")}>The row limit cut this result; chart the full result in {engineName}</button>
            )}
            {useDatabase && db.status === "done" && (
              <button type="button" className="font-medium text-sky-700 underline dark:text-sky-300" onClick={() => setShowSql(value => !value)}>{showSql ? "Hide SQL" : "Show SQL"}</button>
            )}
          </div>
          {showSql && useDatabase && db.status === "done" && (
            <pre data-testid="chart-sql" className="max-h-40 overflow-auto border-t border-slate-200 bg-slate-50 px-2 py-1 font-mono text-[11px] text-slate-700 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300">{db.query.sql}</pre>
          )}
        </div>
        {settingsOpen && <Settings config={config} result={result} kinds={kinds} update={update} />}
      </div>
    </div>
  );
}

function ExportMenu({ disabled, onPNG, onSVG, onCopy, onCSV }: { disabled: boolean; onPNG: () => void; onSVG: () => void; onCopy: () => void; onCSV: () => void }) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (event: MouseEvent) => { if (!ref.current?.contains(event.target as Node)) setOpen(false); };
    const escape = (event: KeyboardEvent) => { if (event.key === "Escape") setOpen(false); };
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", escape);
    return () => { document.removeEventListener("mousedown", close); document.removeEventListener("keydown", escape); };
  }, [open]);
  const item = (label: string, action: () => void) => (
    <button type="button" role="menuitem" className="block w-full px-3 py-1.5 text-left text-xs text-slate-700 hover:bg-slate-100 dark:text-slate-200 dark:hover:bg-slate-800" onClick={() => { setOpen(false); action(); }}>{label}</button>
  );
  return (
    <div ref={ref} className="relative">
      <button type="button" className={button} disabled={disabled} aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(value => !value)} title="Export the chart">
        <Icon name="download" size={12} /> Export
      </button>
      {open && (
        <div role="menu" className="absolute right-0 top-7 z-20 w-48 overflow-hidden rounded-md border border-slate-200 bg-white py-1 shadow-lg dark:border-slate-700 dark:bg-slate-900">
          {item("PNG image (2×)", onPNG)}
          {item("SVG vector image", onSVG)}
          {item("Copy image", onCopy)}
          {item("Chart data as CSV", onCSV)}
        </div>
      )}
    </div>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="border-b border-slate-200 px-3 py-2 dark:border-slate-800">
      <h3 className="mb-1.5 text-[11px] font-semibold uppercase tracking-wide text-slate-400">{title}</h3>
      <div className="flex flex-col gap-1.5">{children}</div>
    </section>
  );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="grid grid-cols-[84px_minmax(0,1fr)] items-center gap-2 text-xs text-slate-600 dark:text-slate-300">
      <span>{label}</span>
      {children}
    </label>
  );
}

function Toggle({ label, checked, onChange, disabled }: { label: string; checked: boolean; onChange: (value: boolean) => void; disabled?: boolean }) {
  return (
    <label className={`flex items-center gap-2 text-xs text-slate-600 dark:text-slate-300 ${disabled ? "opacity-40" : ""}`}>
      <input type="checkbox" checked={checked} disabled={disabled} onChange={event => onChange(event.target.checked)} className="h-3.5 w-3.5 accent-slate-900 dark:accent-slate-100" />
      {label}
    </label>
  );
}

function ColumnSelect({ label, value, onChange, result, kinds, allow, empty }: { label: string; value: string | null | undefined; onChange: (value: string | null) => void; result: QueryResult; kinds: ColumnKind[]; allow?: ColumnKind[]; empty?: string }) {
  return (
    <Select size="sm" aria-label={label} className="min-w-0 w-full" value={value ?? ""} onChange={event => onChange(event.target.value || null)}>
      {empty !== undefined && <option value="">{empty}</option>}
      {result.columns.map((column, index) => (
        <option key={column} value={column} disabled={allow ? !allow.includes(kinds[index]) : false}>{kindMarks[kinds[index]]}  {column}</option>
      ))}
    </Select>
  );
}

const cartesianTypes: ChartType[] = ["bar", "line", "area"];

function Settings({ config, result, kinds, update }: { config: ChartConfig; result: QueryResult; kinds: ColumnKind[]; update: (patch: Partial<ChartConfig>) => void }) {
  const t = config.type;
  const xKind = config.x ? kinds[result.columns.indexOf(config.x)] : null;
  const cartesian = cartesianTypes.includes(t);
  const pie = t === "pie" || t === "donut";
  const setSeries = (index: number, patch: Partial<SeriesConfig>) => update({ series: config.series.map((series, i) => (i === index ? { ...series, ...patch } : series)) });
  const numeric: ColumnKind[] = ["number"];
  const aggregations: Aggregation[] = ["none", "sum", "avg", "min", "max", "median", "count", "countDistinct"];
  const multiSeries = cartesian || t === "scatter" || t === "histogram" || t === "boxplot";
  const usesAgg = cartesian || pie || t === "heatmap" || t === "range";
  const setRole = (role: keyof ChartConfig["roles"]) => (value: string | null) => update({ roles: { ...config.roles, [role]: value ?? undefined } });
  return (
    <aside aria-label="Chart settings" className="w-72 shrink-0 overflow-y-auto border-l border-slate-200 bg-slate-50/60 dark:border-slate-800 dark:bg-slate-950">
      <Section title="Data">
        {t !== "histogram" && (
          <Row label={pie ? "Slices" : t === "boxplot" ? "Group (X)" : "X axis"}>
            <ColumnSelect label="X axis" value={config.x} onChange={x => update({ x })} result={result} kinds={kinds} empty={cartesian || t === "boxplot" ? (t === "boxplot" ? "All rows" : "Row number") : undefined} allow={t === "scatter" || t === "bubble" ? ["number", "time", "category"] : undefined} />
          </Row>
        )}
        {t === "heatmap" && <Row label="Y axis"><ColumnSelect label="Y axis" value={config.roles.y} onChange={setRole("y")} result={result} kinds={kinds} /></Row>}
        {t === "candlestick" && (["open", "high", "low", "close"] as const).map(role => (
          <Row key={role} label={role[0].toUpperCase() + role.slice(1)}><ColumnSelect label={role} value={config.roles[role]} onChange={setRole(role)} result={result} kinds={kinds} allow={numeric} /></Row>
        ))}
        {t === "range" && (["low", "high"] as const).map(role => (
          <Row key={role} label={role === "low" ? "Low" : "High"}><ColumnSelect label={`Range ${role}`} value={config.roles[role]} onChange={setRole(role)} result={result} kinds={kinds} allow={numeric} /></Row>
        ))}
        {t === "bubble" && <Row label="Size"><ColumnSelect label="Bubble size" value={config.roles.size} onChange={setRole("size")} result={result} kinds={kinds} allow={numeric} /></Row>}
        {t !== "candlestick" && (
          <div className="flex flex-col gap-1.5" role="group" aria-label="Series">
            <div className="text-xs text-slate-600 dark:text-slate-300">{t === "range" ? "Line through the band" : t === "histogram" || t === "boxplot" ? "Values" : t === "scatter" || t === "bubble" ? "Y axis" : "Measures"}</div>
            {config.series.map((series, index) => (
              <div key={index} className="rounded border border-slate-200 bg-white p-1.5 dark:border-slate-800 dark:bg-slate-900" data-testid="series-row">
                <div className="flex items-center gap-1">
                  {usesAgg && (
                    <Select size="sm" aria-label={`Series ${index + 1} aggregate`} className="w-[92px] shrink-0" value={series.agg} onChange={event => setSeries(index, { agg: event.target.value as Aggregation })}>
                      {aggregations.filter(agg => !(pie || t === "heatmap") || agg !== "none").map(agg => <option key={agg} value={agg}>{aggregationLabels[agg]}</option>)}
                    </Select>
                  )}
                  <Select size="sm" aria-label={`Series ${index + 1} column`} className="min-w-0 w-full" value={series.column} onChange={event => setSeries(index, { column: event.target.value })}>
                    {series.agg === "count" && <option value="">All rows</option>}
                    {result.columns.map((column, i) => <option key={column} value={column} disabled={series.agg !== "count" && series.agg !== "countDistinct" && kinds[i] !== "number"}>{kindMarks[kinds[i]]}  {column}</option>)}
                  </Select>
                  {multiSeries && config.series.length > 1 && (
                    <button type="button" aria-label={`Remove series ${index + 1}`} className="px-1 text-slate-400 hover:text-rose-500" onClick={() => update({ series: config.series.filter((_, i) => i !== index) })}>×</button>
                  )}
                </div>
                {cartesian && (
                  <div className="mt-1 flex items-center gap-1">
                    <Select size="sm" aria-label={`Series ${index + 1} type`} className="min-w-0 flex-1" value={series.type ?? ""} onChange={event => setSeries(index, { type: (event.target.value || undefined) as SeriesType | undefined })}>
                      <option value="">As chart</option>
                      <option value="bar">Bar</option>
                      <option value="line">Line</option>
                      <option value="area">Area</option>
                      <option value="scatter">Points</option>
                    </Select>
                    <Select size="sm" aria-label={`Series ${index + 1} axis`} className="min-w-0 flex-1" value={series.axis ?? "left"} onChange={event => setSeries(index, { axis: event.target.value as "left" | "right" })}>
                      <option value="left">{config.horizontal ? "Bottom" : "Left"} axis</option>
                      <option value="right">{config.horizontal ? "Top" : "Right"} axis</option>
                    </Select>
                    {!config.groupBy && <input type="color" aria-label={`Series ${index + 1} color`} value={series.color ?? palette[index % palette.length]} onChange={event => setSeries(index, { color: event.target.value })} className="h-7 w-8 shrink-0 cursor-pointer rounded border border-slate-200 bg-white p-0.5 dark:border-slate-700 dark:bg-slate-900" />}
                  </div>
                )}
              </div>
            ))}
            {multiSeries && (
              <button type="button" className="flex h-6 w-fit items-center gap-1 rounded border border-dashed border-slate-300 px-2 text-xs font-medium text-slate-500 hover:border-slate-400 hover:text-slate-700 dark:border-slate-700 dark:text-slate-400" onClick={() => {
                const used = new Set(config.series.map(series => series.column));
                const next = result.columns.find((column, i) => kinds[i] === "number" && !used.has(column) && column !== config.x) ?? result.columns.find((_, i) => kinds[i] === "number") ?? "";
                update({ series: [...config.series, { column: next, agg: config.series[0]?.agg ?? (next ? "none" : "count") }] });
              }}>
                <Icon name="plus" size={11} /> Add series
              </button>
            )}
          </div>
        )}
        {(cartesian || t === "scatter" || t === "bubble" || t === "histogram") && (
          <Row label={t === "scatter" || t === "bubble" ? "Color by" : "Split by"}>
            <ColumnSelect label="Split by" value={config.groupBy} onChange={groupBy => update({ groupBy })} result={result} kinds={kinds} empty="Nothing" />
          </Row>
        )}
        {xKind === "time" && t !== "scatter" && t !== "bubble" && (
          <Row label="Time bucket">
            <Select size="sm" aria-label="Time bucket" className="min-w-0 w-full" value={config.bucket} onChange={event => update({ bucket: event.target.value as TimeBucket })}>
              {(["auto", "none", "minute", "hour", "day", "week", "month", "quarter", "year"] as TimeBucket[]).map(bucket => <option key={bucket} value={bucket}>{bucket === "auto" ? "Automatic" : bucket === "none" ? "Exact values" : bucket[0].toUpperCase() + bucket.slice(1)}</option>)}
            </Select>
          </Row>
        )}
        {(cartesian || pie) && (
          <>
            <Row label="Sort">
              <Select size="sm" aria-label="Sort" className="min-w-0 w-full" value={config.sort} onChange={event => update({ sort: event.target.value as SortOrder })}>
                <option value="x">{xKind === "category" ? "By name" : "By X"}</option>
                <option value="value-desc">Largest first</option>
                <option value="value-asc">Smallest first</option>
                <option value="none">As returned</option>
              </Select>
            </Row>
            {xKind !== "time" && xKind !== "number" && (
              <Row label="Top">
                <input aria-label="Top categories" type="number" min={1} placeholder="All" className={field} value={config.limit ?? ""} onChange={event => update({ limit: event.target.value ? Math.max(1, Number(event.target.value)) : null })} />
              </Row>
            )}
          </>
        )}
        {t === "histogram" && (
          <Row label="Bins">
            <input aria-label="Bins" type="number" min={0} max={200} placeholder="Auto" className={field} value={config.bins || ""} onChange={event => update({ bins: Math.min(200, Math.max(0, Number(event.target.value) || 0)) })} />
          </Row>
        )}
      </Section>
      <Section title="Appearance">
        <Row label="Title"><input aria-label="Chart title" className={field} value={config.title} placeholder="None" onChange={event => update({ title: event.target.value })} /></Row>
        {cartesian && (
          <Row label="Stacking">
            <Select size="sm" aria-label="Stacking" className="min-w-0 w-full" value={config.stack} onChange={event => update({ stack: event.target.value as StackMode })}>
              <option value="none">Side by side</option>
              <option value="stacked">Stacked</option>
              <option value="percent">Stacked to 100%</option>
            </Select>
          </Row>
        )}
        <div className="grid grid-cols-2 gap-1.5 pt-0.5">
          {cartesian && <Toggle label="Horizontal" checked={config.horizontal} onChange={horizontal => update({ horizontal })} />}
          {(cartesian || t === "range") && <Toggle label="Smooth lines" checked={config.smooth} onChange={smooth => update({ smooth })} />}
          <Toggle label="Data labels" checked={config.labels} onChange={labels => update({ labels })} />
          {!pie && t !== "heatmap" && <Toggle label="Log scale" checked={config.logScale} onChange={logScale => update({ logScale })} disabled={config.stack === "percent"} />}
          <Toggle label="Legend" checked={config.legend} onChange={legend => update({ legend })} />
          {!pie && <Toggle label="Zoom" checked={config.zoom} onChange={zoom => update({ zoom })} />}
        </div>
      </Section>
    </aside>
  );
}
