import { lazy, memo, Suspense, useEffect, useMemo, useRef, useState, type ClipboardEvent } from "react";
import { Icon } from "../../components/Icon";
import { useActiveExtensions } from "../../app/extensions";
import { KeyBadge, Modal, Select } from "../../components/ui";
import type { QueryResult, SchemaInfo } from "./api";
import { cellPreview, cellText, isShortened } from "./cellText";
import { dateHint, digitGroups, documentPreview, isDocument, isRightAligned, shownText } from "./cellFormat";
import CellValue from "./CellValue";
import CellInspector from "./CellInspector";
import { deleteStatements, editTarget, insertStatements, updateStatements, type EditTarget } from "./rowEdits";
import SqlCode from "./SqlCode";
import { colorizeJson } from "./monacoSetup";
import { insertTarget, resultCSV, resultInserts, resultJSON, resultMarkdown, resultTSV } from "./resultExport";
import { createPortal } from "react-dom";
import { dismissesMenu } from "../../components/menuDismiss";
import { useMenuPortalStyle } from "../../components/menuPortal";
import { filteredIndexes, filterIsSet, type ResultFilter, type FilterOperator } from "./resultFilter";
import { autoColumnWidths, densities, densityOrder, gridWindow, gutterWidth, isXmlColumn, type GridDensity } from "./gridLayout";
import { gridDensity, gridDigitGroups, setGridDensity, setGridDigitGroups } from "../../lib/preferences";
import { sortRowIndexes } from "./resultSort";
import { resultColumns, type ColumnReference, type ResultColumn } from "./resultSchema";
import type { ChartSource } from "../chart/ChartView";

// The chart library is loaded the first time a chart opens, so the grid
// doesn't carry it.
const ChartView = lazy(() => import("../chart/ChartView"));

// Renders a query result set. How a value is shown is decided in
// cellFormat.ts; copying and exporting use the value itself. Sorting and exports cover the currently received, bounded rows.
export interface ResultEditing {
  engine: string;
  /** Primary-key column names of a table, or null when it has none. */
  primaryKey: (schema: string, table: string) => string[] | null;
  /** Runs the statements through the editor, then reloads the result. */
  onApply: (statements: string[]) => void;
}

type CellEdits = Map<number, Map<number, string | null>>;

/** Opens the row a foreign key value points at. */
export type FollowReference = (reference: ColumnReference, value: unknown, type?: string) => void;

const emptyFilter: ResultFilter = { column: -1, operator: "contains", value: "" };
const filterOperators: Record<FilterOperator, string> = { contains: "Contains", eq: "Equals", neq: "Does not equal", gt: ">", gte: "≥", lt: "<", lte: "≤", null: "Is NULL", notNull: "Is not NULL" };

interface ResultsGridProps {
  result: QueryResult;
  editing?: ResultEditing;
  engine?: string;
  /** The schema and statement behind the result, for its column headers and foreign keys. */
  schema?: SchemaInfo;
  sql?: string;
  onFollow?: FollowReference;
  onFilteredCount?: (shown: number, total: number) => void;
  onExportParquet?: () => Promise<void>;
  chartSource?: ChartSource;
}

function ResultsGrid({ result, editing, engine, schema, sql, onFollow, onFilteredCount, onExportParquet, chartSource }: ResultsGridProps) {
  // What the filter panel holds, and what Run last applied to the rows.
  const [draftFilters, setDraftFilters] = useState<ResultFilter[]>([]);
  const [filters, setFilters] = useState<ResultFilter[]>([]);
  const filtersChanged = JSON.stringify(draftFilters.filter(filterIsSet)) !== JSON.stringify(filters);
  const columns = useMemo(() => resultColumns(result, schema, sql), [result, schema, sql]);
  // How tightly the grid packs its rows and columns, remembered per browser.
  const [density, setDensity] = useState<GridDensity>(() => gridDensity());
  const chooseDensity = (next: GridDensity) => { setDensity(next); setGridDensity(next); };
  const [grouped, setGrouped] = useState(gridDigitGroups);
  const hasNumbers = useMemo(() => result.rows.slice(0, 100).some(row => row.some(digitGroups)), [result.rows, result.rowCount]);
  const [filterPanelOpen, setFilterPanelOpen] = useState(false);
  const indexes = useMemo(() => filteredIndexes(result.rows, filters, result.columnTypes), [result.rows, result.rowCount, result.columnTypes, filters]);
  const visibleResult = useMemo(() => ({ ...result, rows: indexes.map(index => result.rows[index]), rowCount: indexes.length }), [result, indexes]);
  // Reported through a ref so the effect depends on the numbers alone. A
  // caller that passes an inline callback would otherwise re-run this on
  // every one of its renders, and a report that re-rendered the caller would
  // then spin both of them.
  const reportCount = useRef(onFilteredCount);
  reportCount.current = onFilteredCount;
  useEffect(() => { reportCount.current?.(indexes.length, result.rows.length); }, [indexes.length, result.rows.length]);
  // Document engines return one JSON document per row; that reads better as
  // JSON than as a grid with a single stringified column, so it's the default
  // view for them. Every other engine still opens as Grid.
  const jsonByDefault = engine === "mongodb" || engine === "elasticsearch";
  const [view, setView] = useState<"grid" | "text" | "json" | "chart">(jsonByDefault ? "json" : "grid");
  // The chart can sit beside the grid, so a filter typed in the grid redraws it.
  const [split, setSplit] = useState(false);
  const filtering = filters.length > 0;
  const target = useMemo(() => (editing ? editTarget(result.columnOrigins, editing.primaryKey) : null), [editing, result.columnOrigins]);
  const [editMode, setEditMode] = useState(false);
  const [edits, setEdits] = useState<CellEdits>(() => new Map());
  // Rows typed in at the end of the grid, and rows marked for deletion.
  const [drafts, setDrafts] = useState<Map<number, string | null>[]>([]);
  const [deletions, setDeletions] = useState<Set<number>>(() => new Set());
  const [reviewing, setReviewing] = useState(false);
  const changeCount = [...edits.values()].reduce((count, row) => count + row.size, 0) + drafts.length + deletions.size;
  const statements = useMemo(() => {
    if (!editing || !target) return [];
    const types = result.columnTypes;
    return [
      ...insertStatements(editing.engine, target, drafts, types),
      ...updateStatements(editing.engine, target, [...edits.entries()].map(([row, values]) => ({ row: result.rows[row], values })), types),
      ...deleteStatements(editing.engine, target, [...deletions].map((row) => result.rows[row]), types),
    ];
  }, [editing, target, edits, drafts, deletions, result.rows, result.columnTypes]);

  // A new result starts clean.
  useEffect(() => {
    setEdits(new Map());
    setDrafts([]);
    setDeletions(new Set());
    setEditMode(false);
  }, [result]);

  function setDraftCell(draft: number, column: number, value: string | null) {
    setDrafts((current) => current.map((row, index) => (index === draft ? new Map(row).set(column, value) : row)));
  }

  function toggleDeletion(row: number) {
    setDeletions((current) => {
      const next = new Set(current);
      if (!next.delete(row)) next.add(row);
      return next;
    });
  }

  function discard() {
    setEdits(new Map());
    setDrafts([]);
    setDeletions(new Set());
  }

  function setCell(row: number, column: number, value: string | null) {
    setEdits((current) => {
      const next = new Map(current);
      const values = new Map(next.get(row) ?? []);
      const original = result.rows[row]?.[column];
      if (value === null ? original == null : original != null && cellText(original) === value) values.delete(column);
      else values.set(column, value);
      if (values.size) next.set(row, values);
      else next.delete(row);
      return next;
    });
  }

  if (result.columns.length === 0) {
    return (
      <p className="p-3 text-[13px] text-emerald-700 dark:text-emerald-300">
        OK · {result.rowCount} row(s) affected · {result.durationMs}ms
      </p>
    );
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex min-h-9 flex-wrap items-center gap-2 border-b border-slate-200 bg-white px-2 py-1 text-xs text-slate-500 dark:border-slate-800 dark:bg-slate-950">
        <div className="flex items-center gap-0.5 rounded-md border border-slate-200 p-0.5 dark:border-slate-800">
          <ViewToggle active={view === "grid" && !split} onClick={() => { setSplit(false); setView("grid"); }} icon="grid" label="Grid" />
          <ViewToggle active={view === "text" && !split} onClick={() => { setSplit(false); setView("text"); }} icon="text" label="Text" />
          <ViewToggle active={view === "json" && !split} onClick={() => { setSplit(false); setView("json"); }} icon="braces" label="JSON" />
          <ViewToggle active={view === "chart" || split} onClick={() => setView("chart")} icon="chart" label="Chart" />
        </div>
        <span className="h-4 w-px bg-slate-200 dark:bg-slate-800" />
        {editing && (
          <button
            type="button"
            disabled={!target}
            onClick={() => setEditMode((value) => !value)}
            title={target ? "Double-click a cell to change it" : "Editing needs a result from one table that includes its primary key"}
            className={`flex h-6 items-center gap-1 rounded border px-2 font-medium transition disabled:cursor-not-allowed disabled:opacity-40 ${editMode ? "border-amber-200 bg-amber-100 text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300" : "border-slate-200 bg-white text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"}`}
          >
            <Icon name="pencil" size={12} />
            {editMode ? `Editing ${target?.table ?? ""}` : "Edit rows"}
          </button>
        )}
        {editMode && target && (
          <button type="button" onClick={() => setDrafts((current) => [...current, new Map()])} title="Type a new row at the end of the grid" className="flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 font-medium text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800">
            <Icon name="plus" size={12} />
            Add row
          </button>
        )}
        {changeCount > 0 && (
          <>
            <button type="button" onClick={() => setReviewing(true)} className="flex h-6 items-center rounded bg-emerald-600 px-2 font-medium text-white hover:bg-emerald-500">
              Review {changeCount} change{changeCount === 1 ? "" : "s"}
            </button>
            <button type="button" onClick={discard} className="flex h-6 items-center rounded px-2 font-medium text-slate-500 hover:text-slate-800 dark:hover:text-slate-200">
              Discard
            </button>
          </>
        )}
        <button
          type="button"
          onClick={() => setFilterPanelOpen((open) => {
            const next = !open;
            if (next && draftFilters.length === 0) setDraftFilters([emptyFilter]);
            return next;
          })}
          title="Filter the rows already loaded, without querying the database again"
          className={`flex h-6 items-center gap-1 rounded border px-2 font-medium transition ${filters.length ? "border-sky-200 bg-sky-100 text-sky-800 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300" : "border-slate-200 bg-white text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"}`}
        >
          <Icon name="filter" size={12} />
          Filter{filters.length ? ` (${filters.length})` : ""}
        </button>
        <div className="ml-auto flex items-center gap-1">
          <button
            type="button"
            onClick={() => chooseDensity(densityOrder[(densityOrder.indexOf(density) + 1) % densityOrder.length])}
            title={densities[density].title}
            aria-label={`Row density: ${densities[density].label}`}
            className="flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 font-medium text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"
          >
            <Icon name={density === "comfortable" ? "text" : "grid"} size={12} />
            {densities[density].label}
          </button>
          {(grouped || hasNumbers) && (
            <button
              type="button"
              aria-pressed={grouped}
              onClick={() => { setGrouped(!grouped); setGridDigitGroups(!grouped); }}
              title="Show large numbers with their digits in groups of three. Copies and exports keep the plain number."
              className={`flex h-6 items-center rounded border px-2 font-medium tabular-nums ${grouped ? "border-sky-200 bg-sky-100 text-sky-800 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300" : "border-slate-200 bg-white text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"}`}
            >
              <span aria-hidden="true">10<span className="ml-[0.28em]">000</span></span>
              <span className="sr-only">Group digits</span>
            </button>
          )}
          <CopyMenu result={visibleResult} engine={engine} />
          <ExportButton result={visibleResult} kind="csv" />
          <ExportButton result={visibleResult} kind="json" />
          {onExportParquet && <ParquetExport onExport={onExportParquet} />}
        </div>
      </div>
      {filterPanelOpen && <form onSubmit={event => { event.preventDefault(); setFilters(draftFilters.filter(filterIsSet)); }} className="flex max-h-40 shrink-0 flex-col gap-1.5 overflow-auto border-b border-slate-200 px-2 py-1.5 text-xs dark:border-slate-800">
        <div className="flex justify-between text-[11px] text-slate-500">
          <span>On the rows already loaded here — no query is sent</span>
          {(filters.length > 0 || draftFilters.some(filterIsSet)) && (
            <button type="button" onClick={() => { setFilters([]); setDraftFilters([emptyFilter]); }} className="font-medium text-rose-500 underline decoration-rose-300 decoration-1 underline-offset-2 hover:text-rose-600 hover:decoration-rose-400 dark:text-rose-400 dark:decoration-rose-700 dark:hover:text-rose-300">
              Clear filters
            </button>
          )}
        </div>
        {draftFilters.map((filter, index) => {
          const update = (patch: Partial<ResultFilter>) => setDraftFilters(current => current.map((item, i) => i === index ? { ...item, ...patch } : item));
          const field = "h-7 rounded border border-slate-200 bg-white px-2 dark:border-slate-700 dark:bg-slate-900";
          return <div key={index} className="flex items-center gap-2">
            <Select size="sm" aria-label={`Filter ${index + 1} column`} className="w-48 shrink-0" value={filter.column} onChange={e => update({ column: Number(e.target.value) })}><option value={-1}>Any column</option>{result.columns.map((column, i) => <option key={i} value={i}>{column}</option>)}</Select>
            <Select size="sm" aria-label={`Filter ${index + 1} operator`} className="w-36 shrink-0" value={filter.operator} onChange={e => update({ operator: e.target.value as FilterOperator })}>{Object.entries(filterOperators).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</Select>
            {!["null", "notNull"].includes(filter.operator) && <input aria-label={`Filter ${index + 1} value`} className={`${field} min-w-0 flex-1`} value={filter.value} onChange={e => update({ value: e.target.value })} placeholder="Value" />}
            <button type="button" aria-label={`Remove filter ${index + 1}`} onClick={() => setDraftFilters(current => current.filter((_, i) => i !== index))} className="text-slate-400 hover:text-slate-700 dark:hover:text-slate-200">×</button>
          </div>;
        })}
        <div className="flex items-center gap-2">
        <button type="submit" title="Apply the filter to the loaded rows (Enter)" className={`flex h-6 items-center gap-1 rounded px-2.5 font-medium text-white ${filtersChanged ? "bg-emerald-600 hover:bg-emerald-500" : "bg-slate-400 dark:bg-slate-600"}`}>
          <Icon name="play" size={11} />
          Run filter
        </button>
        <button
          type="button"
          onClick={() => setDraftFilters(current => [...current, emptyFilter])}
          className="flex h-6 w-fit items-center gap-1 rounded border border-dashed border-slate-300 px-2 font-medium text-slate-500 hover:border-slate-400 hover:text-slate-700 dark:border-slate-700 dark:text-slate-400 dark:hover:border-slate-600 dark:hover:text-slate-200"
        >
          <Icon name="plus" size={11} />
          Add condition
        </button>
        {draftFilters.length > 1 && <span className="text-[11px] text-slate-400">All conditions must match</span>}
        {filtersChanged && <span role="status" className="text-[11px] text-slate-400">Not applied yet</span>}
        </div>
      </form>}
      {view === "chart" || split ? (
        <div className={`flex min-h-0 flex-1 ${split ? "divide-x divide-slate-200 dark:divide-slate-800" : ""}`}>
          {split && (
            <div className="min-h-0 w-[42%] min-w-[260px] shrink-0 overflow-auto" data-testid="chart-split-grid">
              <GridView result={result} columns={columns} onFollow={onFollow} indexes={indexes} filterKey={filters} density={density} grouped={grouped} editable={editMode ? target : null} edits={edits} onEdit={setCell} drafts={drafts} onDraftEdit={setDraftCell} deletions={deletions} onToggleDelete={toggleDeletion} />
            </div>
          )}
          <div className="min-h-0 min-w-0 flex-1">
            <Suspense fallback={<p className="p-3 text-xs text-slate-500">Loading the chart…</p>}>
              <ChartView result={visibleResult} engine={engine} source={chartSource} filtered={filtering} split={split} onSplit={next => { setSplit(next); setView(next ? "grid" : "chart"); }} />
            </Suspense>
          </div>
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto">
          {view === "grid" ? (
            <GridView result={result} columns={columns} onFollow={onFollow} indexes={indexes} filterKey={filters} density={density} grouped={grouped} editable={editMode ? target : null} edits={edits} onEdit={setCell} drafts={drafts} onDraftEdit={setDraftCell} deletions={deletions} onToggleDelete={toggleDeletion} />
          ) : view === "text" ? <TextView result={visibleResult} /> : <JsonView result={visibleResult} />}
        </div>
      )}
      {reviewing && editing && (
        <Modal title="Apply changes" onClose={() => setReviewing(false)} size="lg">
          <div className="space-y-3">
            <p className="text-[13px] text-slate-600 dark:text-slate-300">
              These statements run in the editor like any query, so policies apply and, in manual commit mode, nothing is saved until you press Commit. The result reloads afterwards.
            </p>
            <SqlCode sql={statements.map((statement) => statement + ";").join("\n")} className="max-h-72 rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-900" />
            <div className="flex justify-end gap-2">
              <button type="button" onClick={() => setReviewing(false)} className="inline-flex h-8 items-center rounded-md border border-slate-200 px-3 text-[13px] text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800">Cancel</button>
              <button type="button" disabled={!statements.length} onClick={() => { editing.onApply(statements); setReviewing(false); discard(); setEditMode(false); }} className="inline-flex h-8 items-center rounded-md bg-emerald-600 px-3 text-[13px] font-medium text-white hover:bg-emerald-500 disabled:opacity-50">
                Apply {statements.length} statement{statements.length === 1 ? "" : "s"}
              </button>
            </div>
          </div>
        </Modal>
      )}
    </div>
  );
}

function GridView({ result, columns, onFollow, indexes, filterKey, density, grouped, editable, edits, onEdit, drafts = [], onDraftEdit, deletions, onToggleDelete }: { result: QueryResult; columns: ResultColumn[]; onFollow?: FollowReference; indexes: number[]; filterKey: ResultFilter[]; density: GridDensity; grouped: boolean; editable?: EditTarget | null; edits?: CellEdits; onEdit?: (row: number, column: number, value: string | null) => void; drafts?: Map<number, string | null>[]; onDraftEdit?: (draft: number, column: number, value: string | null) => void; deletions?: Set<number>; onToggleDelete?: (row: number) => void }) {
  const [editingCell, setEditingCell] = useState<{ row: number; column: number; text: string } | null>(null);
  const Mark = useActiveExtensions().find((item) => item.columnMark)?.columnMark;
  const [cellView, setCellView] = useState<{ column: number; value: unknown } | null>(null);
  const metrics = densities[density];
  const [widths, setWidths] = useState<Record<number, number>>({});
  // A column is as wide as what it holds. Giving every column the same
  // generous width is what made this grid show a third of the columns a
  // database client shows on the same screen.
  // Keys are names more than amounts, so their digits stay together.
  const groups = (index: number) => grouped && !columns[index].primaryKey && !columns[index].references;
  const autoWidths = useMemo(
    () => autoColumnWidths(result.columns, result.rows, columns.map(column => column.type), density, columns.map(column => Number(column.primaryKey) + Number(Boolean(column.references))),
      (value, index) => shownText(value, result.columnTypes?.[index]).length + (groups(index) ? (digitGroups(value)?.groups.length ?? 0) * 0.5 : 0)),
    // rowCount as well as the array: the rows array is reused while a result
    // streams in, so without it the columns stay as wide as the first chunk
    // made them.
    [result.columns, result.rows, result.rowCount, result.columnTypes, columns, density, grouped],
  );
  // A cell being edited needs room for its input, however narrow its column.
  const columnWidth = (index: number) => Math.max(widths[index] ?? autoWidths[index] ?? 120, editingCell?.column === index ? 180 : 0);
  const gutter = gutterWidth(result.rows.length, density);
  const tableWidth = result.columns.reduce((total, _, index) => total + columnWidth(index), gutter);
  const gutterCell = `sticky left-0 whitespace-nowrap border-r border-slate-300 bg-slate-100 text-right tabular-nums text-slate-400 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-500 ${metrics.cellPadding}`;
  const [sort, setSort] = useState<{ col: number; dir: "asc" | "desc" } | null>(null);
  const scrollerRef = useRef<HTMLDivElement | null>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewportHeight, setViewportHeight] = useState(480);
  const rowHeight = metrics.rowHeight;
  const overscan = 16;

  function toggleSort(col: number) {
    setSort((s) => (!s || s.col !== col ? { col, dir: "asc" } : s.dir === "asc" ? { col, dir: "desc" } : null));
  }

  // Row order as indexes into result.rows, so edits stay tied to their row.
  const order = useMemo(() => {
    if (!sort) return indexes;
    const { col, dir } = sort;
    return sortRowIndexes(result.rows, indexes, col, result.columnTypes?.[col], dir);
    // rowCount grows while a result streams in; the array itself is reused.
  }, [result.rows, result.rowCount, result.columnTypes, sort, indexes]);

  useEffect(() => {
    const el = scrollerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver((entries) => {
      const height = Math.floor(entries[0]?.contentRect.height ?? 0);
      setViewportHeight(height);
    });
    observer.observe(el);
    setViewportHeight(Math.floor(el.clientHeight));
    return () => observer.disconnect();
  }, []);

  useEffect(() => { scrollerRef.current?.scrollTo({ top: 0 }); setScrollTop(0); }, [filterKey]);
  const totalRows = order.length;
  const { start, end, paddingTop, paddingBottom } = gridWindow(totalRows, rowHeight, viewportHeight, scrollTop, overscan);
  const visibleRows = order.slice(start, end);

  return (
    <>
    <div ref={scrollerRef} className="h-full overflow-auto" onScroll={(e) => setScrollTop((e.currentTarget as HTMLDivElement).scrollTop)}>
      <table onCopy={event => copyCells(event, (row, column) => edits?.get(row)?.has(column) ? edits.get(row)!.get(column) : result.rows[row]?.[column])} style={{ width: tableWidth }} className={`table-fixed text-left ${metrics.fontClass}`}>
        <thead className="sticky top-0 z-10 bg-[#f3f4f6] text-slate-500 dark:bg-slate-900 dark:text-slate-400">
          <tr>
            <th aria-label="Row number" style={{ width: gutter }} className={`z-10 border-b ${gutterCell}`} />
            {result.columns.map((c, ci) => {
              const active = sort?.col === ci;
              return (
                <th
                  key={`${ci}:${c}`}
                  onClick={() => toggleSort(ci)}
                  className={`group cursor-pointer select-none overflow-hidden whitespace-nowrap border-b border-r border-slate-200 ${metrics.cellPadding} font-medium hover:bg-slate-200/50 dark:border-slate-800 dark:hover:bg-slate-800/50`}
                  title={`${c}${columns[ci].type ? ` (${columns[ci].type})` : ""}${columns[ci].references ? ` → ${Object.values(columns[ci].references).join(".")}` : ""} — sort by this column`}
                  style={{ width: columnWidth(ci) }}
                >
                  <div className="relative flex items-center gap-1.5">
                    {Mark && <Mark result={result} column={c} />}
                    {columns[ci].primaryKey && <KeyBadge kind="PK" />}
                    {columns[ci].references && <KeyBadge kind="FK" />}
                    <span className="overflow-hidden text-ellipsis text-slate-700 dark:text-slate-200">
                      {c}
                    </span>
                    <Icon
                      name={active ? "chevron-down" : "sort"}
                      size={11}
                      className={`absolute right-1 top-1/2 -mt-[5.5px] bg-[#f3f4f6] transition dark:bg-slate-900 ${active ? "text-brand-500" : "text-slate-400 opacity-0 group-hover:opacity-100 dark:text-slate-500"} ${active && sort?.dir === "asc" ? "rotate-180" : ""}`}
                    />
                    <span role="separator" aria-label={`Resize ${c}`} className="-mr-2 ml-auto h-5 w-2 shrink-0 cursor-col-resize border-r-2 border-transparent hover:border-slate-400 dark:hover:border-slate-500" onClick={event => event.stopPropagation()} onPointerDown={event => {
                      event.preventDefault(); event.stopPropagation();
                      const start = event.clientX, width = event.currentTarget.closest("th")?.getBoundingClientRect().width ?? 120;
                      const move = (ev: PointerEvent) => setWidths(current => ({ ...current, [ci]: Math.max(40, Math.min(1200, width + ev.clientX - start)) }));
                      const up = () => { window.removeEventListener("pointermove", move); window.removeEventListener("pointerup", up); window.removeEventListener("pointercancel", up); };
                      window.addEventListener("pointermove", move); window.addEventListener("pointerup", up); window.addEventListener("pointercancel", up);
                    }} />
                  </div>
                  {columns.some(column => column.type) && <div data-testid="column-type" className="h-3 truncate text-[9.5px] font-normal leading-3 text-slate-400">{columns[ci].type}</div>}
                </th>
              );
            })}
          </tr>
        </thead>
        <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
          {paddingTop > 0 && (
            <tr aria-hidden="true">
              <td colSpan={result.columns.length + 1} style={{ height: `${paddingTop}px`, border: 0, padding: 0 }} />
            </tr>
          )}
          {visibleRows.map((rowIndex, i) => {
            const row = result.rows[rowIndex];
            const rowEdits = edits?.get(rowIndex);
            return (
              <tr key={rowIndex} style={{ height: rowHeight }} className={`hover:bg-slate-50 dark:hover:bg-slate-900 ${deletions?.has(rowIndex) ? "bg-rose-50 line-through decoration-rose-400 dark:bg-rose-500/10" : ""}`}>
                <td className={gutterCell}>
                  {editable && onToggleDelete ? (
                    <button
                      type="button"
                      onClick={() => onToggleDelete(rowIndex)}
                      title={deletions?.has(rowIndex) ? "Keep this row" : "Mark this row for deletion"}
                      className={`w-full text-right no-underline ${deletions?.has(rowIndex) ? "text-rose-600 dark:text-rose-400" : "hover:text-rose-600 dark:hover:text-rose-400"}`}
                    >
                      {deletions?.has(rowIndex) ? "✕" : start + i + 1}
                    </button>
                  ) : start + i + 1}
                </td>
                {row.map((cell, j) => {
                  const canEdit = Boolean(editable && editable.columns[j] && !editable.key.includes(j) && !isShortened(cell));
                  const reference = onFollow && !editable && cell != null ? columns[j].references : undefined;
                  const changed = Boolean(rowEdits?.has(j));
                  const shown = changed ? rowEdits!.get(j) : cell;
                  const inEdit = editingCell?.row === rowIndex && editingCell.column === j;
                  const commit = (value: string | null) => { onEdit?.(rowIndex, j, value); setEditingCell(null); };
                  const type = result.columnTypes?.[j];
                  const inspect = () => setCellView({ column: j, value: cell });
                  const document = !editable && isDocument(cell, type);
                  const hint = dateHint(shown, type);
                  return (
                    <td
                      key={j}
                      data-cell={`${rowIndex}:${j}`}
                      title={[hint, canEdit ? "Double-click to edit" : "Double-click to inspect or copy"].filter(Boolean).join("\n")}
                      onDoubleClick={() => {
                        if (canEdit) { setEditingCell({ row: rowIndex, column: j, text: cellText(shown) }); return; }
                        inspect();
                      }}
                      className={`overflow-hidden text-ellipsis whitespace-nowrap border-r border-slate-100 ${metrics.cellPadding} text-slate-700 dark:border-slate-800 dark:text-slate-200 ${isRightAligned(type, shown) ? "text-right tabular-nums" : ""} ${changed ? "bg-amber-50 dark:bg-amber-500/10" : ""}`}
                    >
                      {inEdit ? (
                        <span className="flex items-center gap-1">
                          <input
                            autoFocus
                            value={editingCell.text}
                            onChange={(event) => setEditingCell({ row: rowIndex, column: j, text: event.target.value })}
                            onKeyDown={(event) => { if (event.key === "Enter") commit(editingCell.text); if (event.key === "Escape") setEditingCell(null); }}
                            onBlur={() => commit(editingCell.text)}
                            className="h-6 w-full min-w-[80px] rounded border border-sky-400 bg-white px-1 font-mono text-[12px] outline-none dark:bg-slate-900"
                          />
                          <button type="button" title="Set NULL" onMouseDown={(event) => { event.preventDefault(); commit(null); }} className="rounded border border-slate-300 px-1 text-[10px] text-slate-500 dark:border-slate-600">NULL</button>
                        </span>
                      ) : reference ? (
                        <button
                          type="button"
                          onClick={() => onFollow!(reference, cell, type)}
                          className="max-w-full truncate text-left text-sky-700 underline decoration-sky-300 underline-offset-2 hover:decoration-sky-600 dark:text-sky-300 dark:decoration-sky-700"
                          title={`Open the row in ${reference.schema}.${reference.table} where ${reference.column} = ${cellPreview(cell)}`}
                        >
                          {cellPreview(cell)}
                        </button>
                      ) : (document || isXmlColumn(type, cell)) && shown != null ? (
                        <button
                          type="button"
                          onClick={inspect}
                          className="w-full truncate text-left text-sky-700 underline decoration-sky-300 underline-offset-2 hover:decoration-sky-600 dark:text-sky-300 dark:decoration-sky-700"
                          title={document ? "Open this document as a tree" : "Open this XML"}
                        >
                          {document ? documentPreview(shown) : cellPreview(shown)}
                        </button>
                      ) : <CellValue value={shown} type={type} grouped={groups(j)} />}
                    </td>
                  );
                })}
              </tr>
            );
          })}
          {paddingBottom > 0 && (
            <tr aria-hidden="true">
              <td colSpan={result.columns.length + 1} style={{ height: `${paddingBottom}px`, border: 0, padding: 0 }} />
            </tr>
          )}
          {drafts.map((draft, draftIndex) => {
            const key = -1 - draftIndex;
            return (
              <tr key={key} style={{ height: rowHeight }} className="bg-emerald-50/60 dark:bg-emerald-500/10">
                <td className={gutterCell}><span className="text-[9px] font-medium uppercase text-emerald-700 dark:text-emerald-300">new</span></td>
                {result.columns.map((_, j) => {
                  const canEdit = Boolean(editable && editable.columns[j]);
                  const value = draft.get(j);
                  const inEdit = editingCell?.row === key && editingCell.column === j;
                  const commit = (text: string | null) => { onDraftEdit?.(draftIndex, j, text); setEditingCell(null); };
                  return (
                    <td
                      key={j}
                      title={canEdit ? "Double-click to type a value; columns left empty keep their default" : "This column cannot be written"}
                      onDoubleClick={() => canEdit && setEditingCell({ row: key, column: j, text: value ?? "" })}
                      className={`overflow-hidden text-ellipsis whitespace-nowrap border-r border-slate-100 ${metrics.cellPadding} text-slate-700 dark:border-slate-800 dark:text-slate-200`}
                    >
                      {inEdit ? (
                        <span className="flex items-center gap-1">
                          <input
                            autoFocus
                            value={editingCell.text}
                            onChange={(event) => setEditingCell({ row: key, column: j, text: event.target.value })}
                            onKeyDown={(event) => { if (event.key === "Enter") commit(editingCell.text); if (event.key === "Escape") setEditingCell(null); }}
                            onBlur={() => commit(editingCell.text)}
                            className="h-6 w-full min-w-[80px] rounded border border-sky-400 bg-white px-1 font-mono text-[12px] outline-none dark:bg-slate-900"
                          />
                          <button type="button" title="Set NULL" onMouseDown={(event) => { event.preventDefault(); commit(null); }} className="rounded border border-slate-300 px-1 text-[10px] text-slate-500 dark:border-slate-600">NULL</button>
                        </span>
                      ) : value === null || value ? <CellValue value={value} /> : <span className="text-slate-300 dark:text-slate-600">default</span>}
                    </td>
                  );
                })}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
    {cellView && <CellInspector column={result.columns[cellView.column]} value={cellView.value} type={result.columnTypes?.[cellView.column]} onClose={() => setCellView(null)} />}
    </>
  );
}

// The text and JSON views show a result in full, which for the ten thousand
// rows the default row cap allows is about a megabyte. Laying all of that out
// at once, and in the JSON view running Monaco's colorizer over it - the
// colorizer wraps every token in its own element and costs more than linearly
// in the length of what it is given - froze the page for sixteen seconds and
// left 470,000 nodes behind. Both views are windowed instead, the way the
// grid windows its rows: the lines on screen are the only ones laid out, and
// the only ones coloured.
const textLineHeight = 20; // leading-5 at text-xs
const textPadding = 12; // p-3, kept off the line offsets
const textOverscan = 60;
// A window that moved with every scrolled pixel would start the colorizer
// again on each one, so it moves a block at a time.
const textBlock = 40;

function WindowedText({ text, colorize }: { text: string; colorize?: (chunk: string) => Promise<string> }) {
  const lines = useMemo(() => text.split("\n"), [text]);
  const scrollerRef = useRef<HTMLDivElement | null>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewportHeight, setViewportHeight] = useState(480);

  useEffect(() => {
    const el = scrollerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver((entries) => setViewportHeight(Math.floor(entries[0]?.contentRect.height ?? 0)));
    observer.observe(el);
    setViewportHeight(Math.floor(el.clientHeight));
    return () => observer.disconnect();
  }, []);

  // A new result starts at the top, like a new result in the grid.
  useEffect(() => { scrollerRef.current?.scrollTo({ top: 0 }); setScrollTop(0); }, [text]);

  const first = Math.max(0, Math.floor((scrollTop / textLineHeight - textOverscan) / textBlock) * textBlock);
  const last = Math.min(lines.length, first + Math.ceil(viewportHeight / textLineHeight) + textOverscan * 2);
  const chunk = useMemo(() => lines.slice(first, last).join("\n"), [lines, first, last]);
  const [html, setHtml] = useState("");

  useEffect(() => {
    if (!colorize) { setHtml(""); return; }
    let alive = true;
    colorize(chunk).then((result) => { if (alive) setHtml(result); }, () => undefined);
    return () => { alive = false; };
  }, [chunk, colorize]);

  const classes = "whitespace-pre px-3 font-mono text-xs leading-5 text-slate-700 dark:text-slate-200";
  return (
    <div ref={scrollerRef} className="h-full overflow-auto" onScroll={(event) => setScrollTop(event.currentTarget.scrollTop)}>
      <div style={{ paddingTop: textPadding + first * textLineHeight, paddingBottom: textPadding + Math.max(0, lines.length - last) * textLineHeight }}>
        {/* Until the colorizer answers, and for a chunk it declines, the same text is shown without colours. */}
        {html ? <pre className={classes} dangerouslySetInnerHTML={{ __html: html }} /> : <pre className={classes}>{chunk}</pre>}
      </div>
    </div>
  );
}

function TextView({ result }: { result: QueryResult }) {
  const text = useMemo(() => {
    const header = result.columns.join("\t");
    const body = result.rows.map((r) => r.map((c) => (c === null || c === undefined ? "NULL" : String(c))).join("\t")).join("\n");
    return header + "\n" + body;
    // rowCount as well as the array: the rows array is reused while a result streams in.
  }, [result.columns, result.rows, result.rowCount]);
  return <WindowedText text={text} />;
}

// A single-column result (Mongo, Elasticsearch and Redis all shape their
// rows this way) is one JSON value per row already — parse it back out
// instead of nesting it in a {"document": "...(escaped)..."} object. A
// multi-column result becomes one object per row, keyed by column name.
function resultToJsonRows(result: QueryResult): unknown[] {
  return result.rows.map((row) => {
    if (result.columns.length === 1) {
      const cell = row[0];
      // Already an object/array cell (Mongo, Elasticsearch): unwrap as-is.
      if (cell !== null && typeof cell === "object") return cell;
      // A JSON-text cell (e.g. a jsonb column) that parses to an
      // object/array: unwrap the same way. A plain string or number keeps
      // its column name below, same as any other single-column result.
      if (typeof cell === "string") {
        try {
          const parsed: unknown = JSON.parse(cell);
          if (parsed !== null && typeof parsed === "object") return parsed;
        } catch { /* not JSON text; fall through to the named-column form */ }
      }
    }
    const doc: Record<string, unknown> = {};
    result.columns.forEach((column, i) => { doc[column] = row[i]; });
    return doc;
  });
}

function JsonView({ result }: { result: QueryResult }) {
  const json = useMemo(() => JSON.stringify(resultToJsonRows(result), null, 2), [result]);
  return <WindowedText text={json} colorize={colorizeJson} />;
}

function ViewToggle({ active, onClick, icon, label }: { active: boolean; onClick: () => void; icon: "grid" | "text" | "braces" | "chart"; label: string }) {
  return (
    <button
      onClick={onClick}
      className={`flex h-6 items-center gap-1.5 rounded px-2 font-medium transition ${
        active ? "bg-slate-100 text-slate-800 dark:bg-slate-800 dark:text-slate-100" : "text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"
      }`}
    >
      <Icon name={icon} size={13} />
      {label}
    </button>
  );
}

function ParquetExport({ onExport }: { onExport: () => Promise<void> }) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  return (
    <>
      {error && <span role="alert" className="max-w-44 truncate text-rose-600 dark:text-rose-400" title={error}>{error}</span>}
      <button
        type="button"
        disabled={pending}
        title="Run this query again and export its result as Parquet"
        className="flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 font-medium text-slate-600 hover:bg-slate-50 disabled:opacity-50 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300"
        onClick={() => {
          setError("");
          setPending(true);
          void onExport().catch((failure: unknown) => setError(failure instanceof Error ? failure.message : "Parquet export failed")).finally(() => setPending(false));
        }}
      >
        <Icon name="save" size={12} />
        {pending ? "Exporting…" : "Parquet"}
      </button>
    </>
  );
}

const SQL_ENGINES = new Set(["postgres", "postgresql", "mysql", "mariadb", "mssql", "sqlserver", "sqlite", "duckdb", "cockroachdb", "clickhouse"]);

// "Copy as" for the rows shown (filters and sort applied), as TablePlus and
// DataGrip offer it: TSV pastes into spreadsheets as cells, Markdown into
// tickets, INSERTs into another database.
function CopyMenu({ result, engine }: { result: QueryResult; engine?: string }) {
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState("");
  const container = useRef<HTMLDivElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const style = useMenuPortalStyle(open, container, 250);
  useEffect(() => {
    if (!open) return;
    const close = (event: MouseEvent | KeyboardEvent) => {
      if (event instanceof KeyboardEvent ? event.key === "Escape" : dismissesMenu(event.target as Node, [container.current, menu.current])) setOpen(false);
    };
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", close);
    return () => { document.removeEventListener("mousedown", close); document.removeEventListener("keydown", close); };
  }, [open]);
  useEffect(() => {
    if (!status) return;
    const timer = setTimeout(() => setStatus(""), 2500);
    return () => clearTimeout(timer);
  }, [status]);
  const rows = result.rows.length;
  const target = insertTarget(result);
  // Only looked for while the menu is open: it reads every cell.
  const shortened = useMemo(() => (open ? result.rows.reduce((count, row) => count + row.filter(isShortened).length, 0) : 0), [open, result.rows]);
  const items = [
    { label: "Copy as TSV", hint: "Pastes into Excel, Numbers or Sheets as cells", text: () => resultTSV(result) },
    { label: "Copy as Markdown table", text: () => resultMarkdown(result) },
    { label: "Copy as CSV", text: () => resultCSV(result) },
    { label: "Copy as JSON", text: () => resultJSON(result) },
    ...(engine && SQL_ENGINES.has(engine) && !shortened ? [{ label: "Copy as INSERT statements", hint: target ? `Into ${[target.schema, target.table].filter(Boolean).join(".")}` : "Into my_table: rename it before running", text: () => resultInserts(engine, result) }] : []),
  ];
  const copy = (text: string) => {
    setOpen(false);
    void navigator.clipboard.writeText(text).then(() => setStatus(`Copied ${rows} row${rows === 1 ? "" : "s"}`), () => setStatus("Clipboard unavailable"));
  };
  return (
    <div ref={container} className="relative">
      <button type="button" aria-haspopup="menu" aria-expanded={open} disabled={!result.columns.length} title="Copy the rows shown" onClick={() => setOpen(value => !value)} className="flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 font-medium text-slate-600 transition hover:bg-slate-50 hover:text-slate-900 disabled:opacity-50 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800">
        <Icon name={status.startsWith("Copied") ? "check" : "copy"} size={12} />
        <span aria-live="polite">{status || "Copy"}</span>
      </button>
      {open && createPortal(
        <div ref={menu} role="menu" style={style} className="z-30 rounded-md border border-slate-200 bg-white py-1 text-[12px] shadow-lg dark:border-slate-800 dark:bg-slate-900">
          {items.map(item => (
            <button key={item.label} role="menuitem" type="button" onClick={() => copy(item.text())} className="block w-full px-3 py-1.5 text-left text-slate-700 hover:bg-slate-50 dark:text-slate-200 dark:hover:bg-slate-800">
              {item.label}
              {item.hint && <span className="block text-[10px] text-slate-400">{item.hint}</span>}
            </button>
          ))}
          {shortened > 0 && <p className="border-t border-slate-100 px-3 py-1.5 text-[10px] leading-4 text-amber-700 dark:border-slate-800 dark:text-amber-300">{shortened} long value{shortened === 1 ? " is" : "s are"} shortened here, so INSERT statements are not offered. Export all rows has them in full.</p>}
        </div>,
        document.body
      )}
    </div>
  );
}

function ExportButton({ result, kind }: { result: QueryResult; kind: "csv" | "json" }) {
  return (
    <button
      onClick={() => downloadResult(result, kind)}
      className="flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 font-medium text-slate-600 transition hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800"
      title={`Export results as ${kind.toUpperCase()}`}
    >
      <Icon name="save" size={12} />
      {kind.toUpperCase()}
    </button>
  );
}

function downloadResult(result: QueryResult, kind: "csv" | "json") {
  let content: string;
  let mime: string;
  if (kind === "json") {
    content = resultJSON(result);
    mime = "application/json";
  } else {
    content = resultCSV(result);
    mime = "text/csv";
  }
  const blob = new Blob([content], { type: `${mime};charset=utf-8` });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `rowset-results-${Date.now()}.${kind}`;
  a.click();
  URL.revokeObjectURL(url);
}

/**
 * Copying whole cells takes the values they hold, not how they are shown. A
 * selection inside one cell is copied as it is.
 */
function copyCells(event: ClipboardEvent<HTMLTableElement>, valueAt: (row: number, column: number) => unknown) {
  if ((event.target as HTMLElement).closest("input")) return;
  const selection = window.getSelection();
  if (!selection?.rangeCount || selection.isCollapsed) return;
  const range = selection.getRangeAt(0);
  const lines = new Map<number, string[]>();
  let whole = true;
  for (const cell of event.currentTarget.querySelectorAll<HTMLElement>("td[data-cell]")) {
    if (!range.intersectsNode(cell)) continue;
    const part = document.createRange();
    part.selectNodeContents(cell);
    if (range.compareBoundaryPoints(Range.START_TO_START, part) > 0) part.setStart(range.startContainer, range.startOffset);
    if (range.compareBoundaryPoints(Range.END_TO_END, part) < 0) part.setEnd(range.endContainer, range.endOffset);
    const text = part.toString();
    if (!text) continue;
    whole = text === cell.textContent;
    const [row, column] = cell.dataset.cell!.split(":").map(Number);
    const value = valueAt(row, column);
    lines.set(row, [...lines.get(row) ?? [], value == null ? "NULL" : cellText(value)]);
  }
  const cells = [...lines.values()];
  if (!cells.length || cells.length === 1 && cells[0].length === 1 && !whole) return;
  event.clipboardData.setData("text/plain", cells.map(line => line.join("\t")).join("\n"));
  event.preventDefault();
}

// The editor re-renders on things the grid does not care about - a cursor
// move, a resize, a status tick - and re-rendering a grid of thousands of
// cells for those is what made the editor feel heavy. Its props are stable
// between runs, so the grid only renders when the result itself changes.
export default memo(ResultsGrid);
