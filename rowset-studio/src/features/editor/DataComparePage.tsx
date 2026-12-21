import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router";
import { Badge, Button, ErrorText, Field, Input, PageHeader, Panel, Select } from "../../components/ui";
import { useConnections } from "../connections/useConnections";
import { forgetSchema, getSchema, listDatabases, runQuery, type SchemaNode, type TableInfo } from "./api";
import { compareRows, readStatement, syncDraft, type RowDifference } from "./dataCompare";
import SqlCode from "./SqlCode";

// Comparing two tables row by row. The schema comparison beside this one says
// whether the structure matches; this says whether the data does, which is the
// other half of the question asked before a change moves between environments.

interface Endpoint { connection: string; database: string; schema: string; table: string }
const empty: Endpoint = { connection: "", database: "", schema: "", table: "" };
// Engines whose rows have no table-and-column shape to line up this way.
const unsupportedEngines = new Set(["mongodb", "redis", "valkey", "elasticsearch", "cassandra"]);
const rowLimits = [1000, 10000, 50000, 200000];

function endpointTable(schema: SchemaNode | undefined, name: string): TableInfo | undefined {
  return schema?.tables.find((table) => table.name === name);
}

export default function DataComparePage() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { data: connections = [] } = useConnections();
  const [source, setSource] = useState<Endpoint>({ ...empty, connection: params.get("connection") ?? "", database: params.get("database") ?? "", table: params.get("table") ?? "" });
  const [target, setTarget] = useState<Endpoint>(empty);
  const [limit, setLimit] = useState(10000);
  const [keyNames, setKeyNames] = useState<string[]>([]);
  const [filter, setFilter] = useState("");
  const [selected, setSelected] = useState("");
  const [draft, setDraft] = useState(false);
  const [notice, setNotice] = useState("");
  const [running, setRunning] = useState(false);
  const comparison = useRef<AbortController | null>(null);
  useEffect(() => () => comparison.current?.abort(), []);
  const [result, setResult] = useState<{
    columns: string[]; key: number[]; differences: RowDifference[]; duplicateKeys: number;
    truncated: boolean; sourceRows: number; targetRows: number; types: (string | undefined)[];
    target: Endpoint; targetEngine: string; limit: number;
  } | null>(null);

  const left = useQuery({ queryKey: ["schema", source.connection, source.database], queryFn: () => getSchema(source.connection, source.database), enabled: !!source.connection });
  const right = useQuery({ queryKey: ["schema", target.connection, target.database], queryFn: () => getSchema(target.connection, target.database), enabled: !!target.connection });
  const a = left.data?.schemas.find((s) => s.name === source.schema) ?? left.data?.schemas[0];
  const b = right.data?.schemas.find((s) => s.name === target.schema) ?? right.data?.schemas[0];
  const sourceTable = endpointTable(a, source.table);
  const targetTable = endpointTable(b, target.table);
  const sourceEngine = connections.find((c) => c.id === source.connection)?.engine ?? "";
  const targetEngine = connections.find((c) => c.id === target.connection)?.engine ?? "";

  // Only the columns both tables have can be compared; the rest are a schema
  // difference, which the schema comparison already reports.
  const shared = useMemo(() => {
    if (!sourceTable || !targetTable) return [];
    const right = new Set(targetTable.columns.map((column) => column.name));
    return sourceTable.columns.filter((column) => right.has(column.name)).map((column) => column.name);
  }, [sourceTable, targetTable]);
  const detectedKey = useMemo(() => (sourceTable?.columns.filter((column) => column.pk).map((column) => column.name) ?? []).filter((name) => shared.includes(name)), [sourceTable, shared]);
  const key = keyNames.length ? keyNames.filter((name) => shared.includes(name)) : detectedKey;
  const ready = !!sourceTable && !!targetTable && shared.length > 0 && key.length > 0;

  function resetComparison() {
    comparison.current?.abort();
    comparison.current = null;
    setRunning(false); setResult(null); setSelected(""); setDraft(false); setNotice("");
  }

  function changeEndpoint(side: "source" | "target", value: Endpoint) {
    resetComparison();
    (side === "source" ? setSource : setTarget)(value);
    setKeyNames([]);
  }

  // A table added since the last visit is not in the stored schema snapshot,
  // and a table that is not listed cannot be chosen.
  async function refresh() {
    resetComparison();
    try {
      await Promise.all([...new Set([source.connection, target.connection].filter(Boolean))].map(forgetSchema));
      await queryClient.invalidateQueries({ queryKey: ["schema"] });
      await Promise.all([source.connection ? left.refetch() : null, target.connection ? right.refetch() : null]);
    } catch (error) { setNotice(error instanceof Error ? error.message : "Could not refresh schemas."); }
  }

  async function compare() {
    if (!ready) return;
    comparison.current?.abort();
    const controller = new AbortController();
    comparison.current = controller;
    setRunning(true); setNotice(""); setResult(null); setSelected(""); setDraft(false);
    try {
      const indexes = key.map((name) => shared.indexOf(name));
      // The SQL bounds each read. The API's optional maxRows field only
      // accepts up to 10,000, while this tool also offers larger comparisons.
      const [sourceResult, targetResult] = await Promise.all([
        runQuery(source.connection, readStatement(sourceEngine, a?.name ?? "", source.table, shared, indexes, limit), source.database, undefined, controller.signal),
        runQuery(target.connection, readStatement(targetEngine, b?.name ?? "", target.table, shared, indexes, limit), target.database, undefined, controller.signal),
      ]);
      if (controller.signal.aborted) return;
      const { differences, duplicateKeys } = compareRows({ columns: shared, rows: sourceResult.rows }, { columns: shared, rows: targetResult.rows }, indexes);
      setResult({
        columns: shared, key: indexes, differences, duplicateKeys,
        // Either side reaching the limit means the rows past it were never
        // read, so what is missing on one side may simply be beyond it.
        truncated: Boolean(sourceResult.truncated || targetResult.truncated || sourceResult.rows.length >= limit || targetResult.rows.length >= limit),
        sourceRows: sourceResult.rows.length, targetRows: targetResult.rows.length,
        types: sourceResult.columnTypes ?? [],
        target: { ...target, schema: b?.name ?? "" }, targetEngine, limit,
      });
    } catch (error) {
      if (controller.signal.aborted) return;
      // A failure on either side also stops the other read.
      controller.abort();
      setNotice(error instanceof Error ? error.message : "Could not read both tables.");
    } finally {
      if (comparison.current === controller) {
        comparison.current = null;
        setRunning(false);
      }
    }
  }

  const visible = useMemo(() => {
    if (!result) return [];
    const search = filter.toLowerCase();
    return search ? result.differences.filter((d) => `${d.key.join(" ")} ${d.status}`.toLowerCase().includes(search)) : result.differences;
  }, [result, filter]);
  const counts = useMemo(() => {
    const counts = { add: 0, change: 0, remove: 0 };
    for (const difference of result?.differences ?? []) counts[difference.status]++;
    return counts;
  }, [result]);
  const current = visible.find((d) => d.id === selected) ?? visible[0];
  const sql = useMemo(() => draft && result
    ? syncDraft(result.targetEngine, result.target.schema, result.target.table, result.columns, result.key, result.differences, result.types)
    : "", [draft, result]);

  return <div className="flex h-full min-h-0 flex-col gap-3">
    <PageHeader icon="table" title="Data comparison" subtitle="Compare the rows of two tables. Source is what the data should be; differences describe what the target holds instead." actions={<><Button onClick={() => void refresh()} disabled={left.isFetching || right.isFetching || !source.connection && !target.connection}>Refresh</Button><Button onClick={() => void compare()} disabled={!ready || running}>{running ? "Reading…" : "Compare"}</Button></>} />
    <div className="grid gap-3 lg:grid-cols-2">
      <EndpointPicker label="Source" value={source} onChange={(v) => changeEndpoint("source", v)} schemas={left.data?.schemas ?? []} />
      <EndpointPicker label="Target" value={target} onChange={(v) => changeEndpoint("target", v)} schemas={right.data?.schemas ?? []} />
    </div>
    <ErrorText>{notice || (left.isError ? `Source: ${left.error.message}` : right.isError ? `Target: ${right.error.message}` : "")}</ErrorText>

    {!source.table || !target.table ? <Panel className="p-8 text-center text-[13px] text-slate-500">Choose a table on each side to compare their rows.</Panel> : <>
      <Panel className="flex flex-wrap items-center gap-x-5 gap-y-3 p-2.5">
        <Field label="Match rows on">
          <Select className="min-w-[180px]" value={key.join(",")} onChange={(event) => { resetComparison(); setKeyNames(event.target.value ? event.target.value.split(",") : []); }}>
            {detectedKey.length > 0 && <option value={detectedKey.join(",")}>{detectedKey.join(", ")} (primary key)</option>}
            {shared.filter((name) => name !== detectedKey.join(",")).map((name) => <option key={name} value={name}>{name}</option>)}
          </Select>
        </Field>
        <Field label="Rows read per side">
          <Select className="w-32" value={limit} onChange={(event) => { resetComparison(); setLimit(Number(event.target.value)); }}>
            {rowLimits.map((value) => <option key={value} value={value}>{value.toLocaleString()}</option>)}
          </Select>
        </Field>
        <span className="text-[12px] text-slate-500">{shared.length} column{shared.length === 1 ? "" : "s"} in both tables</span>
        <button className="ml-auto text-[12px] text-slate-500 hover:text-brand-600" onClick={() => { resetComparison(); setSource(target); setTarget(source); setKeyNames([]); }}>Swap source and target</button>
      </Panel>
      {!key.length && <p className="text-[12px] text-amber-600">These tables have no primary key in common. Choose a column to match rows on; rows cannot be compared by position.</p>}
      {sourceEngine !== targetEngine && !!targetEngine && <p className="text-[12px] text-amber-600">Different engines: values are compared as each one reports them, so a number or a date formatted differently reads as a change.</p>}

      {result && <>
        <Panel className="flex flex-wrap items-center gap-3 p-2.5">
          <span className="text-[12px] text-slate-500">{result.differences.length} difference{result.differences.length === 1 ? "" : "s"} in {result.sourceRows.toLocaleString()} source and {result.targetRows.toLocaleString()} target rows</span>
          {(["add", "change", "remove"] as const).map((status) => <Badge key={status} tone={status === "add" ? "success" : status === "remove" ? "danger" : "warn"}>{counts[status]} {status === "add" ? "missing in target" : status === "remove" ? "only in target" : "different"}</Badge>)}
          <Input className="max-w-xs" aria-label="Filter differences" placeholder="Filter by key…" value={filter} onChange={(event) => setFilter(event.target.value)} />
          <Button className="ml-auto" disabled={!result.differences.length} onClick={() => setDraft(!draft)}>{draft ? "Show differences" : "Sync draft"}</Button>
        </Panel>
        {result.truncated && <p className="text-[12px] text-amber-600">This comparison is partial: the {result.limit.toLocaleString()}-row limit or a stricter policy stopped a read. A row reported as missing may simply be past the limit.</p>}
        {result.duplicateKeys > 0 && <p className="text-[12px] text-amber-600">{result.duplicateKeys} row{result.duplicateKeys === 1 ? "" : "s"} repeated the key being matched on, and only the first of each was compared. Choose a key that is unique to compare the rest.</p>}

        {draft ? <Panel className="flex min-h-0 flex-1 flex-col">
          <div className="flex items-center gap-3 border-b border-slate-200 p-3 dark:border-slate-800">
            <span className="flex-1 text-[12px] text-slate-500">Inserts and updates are written out; deletes are left commented, because a row missing from the source is as often one it has not received yet.</span>
            <Button onClick={() => navigate("/editor", { state: { openSql: sql, connectionId: result.target.connection, database: result.target.database, title: "Data sync" } })}>Open in editor</Button>
            <button className="text-[12px] text-slate-500" onClick={() => { void navigator.clipboard.writeText(sql).then(() => setNotice("Copied sync draft."), () => setNotice("Clipboard unavailable. Open the draft in the editor to copy it.")); }}>Copy</button>
          </div>
          <SqlCode sql={sql} className="min-h-0 flex-1 p-3" />
        </Panel> : result.differences.length === 0 ? <Panel className="p-8 text-center text-[13px] text-slate-500">The compared rows are the same.</Panel> : <div className="grid min-h-0 flex-1 gap-3 xl:grid-cols-[minmax(280px,1fr)_2fr]">
          <Panel className="min-h-0 overflow-auto">
            <ul className="divide-y divide-slate-100 dark:divide-slate-800">{visible.slice(0, 2000).map((d) => <li key={d.id}>
              <button onClick={() => setSelected(d.id)} className={`flex w-full items-center gap-2 px-3 py-2.5 text-left text-[12px] hover:bg-slate-50 dark:hover:bg-slate-900 ${current?.id === d.id ? "bg-slate-100 dark:bg-slate-900" : ""}`}>
                <Badge tone={d.status === "add" ? "success" : d.status === "remove" ? "danger" : "warn"}>{d.status}</Badge>
                <span className="min-w-0 flex-1 truncate font-mono">{d.key.map((value) => (value === null ? "NULL" : String(value))).join(" · ")}</span>
                {d.status === "change" && <span className="text-[11px] text-slate-400">{d.columns.length} column{d.columns.length === 1 ? "" : "s"}</span>}
              </button>
            </li>)}</ul>
            {visible.length > 2000 && <p className="p-4 text-[12px] text-slate-500">Showing the first 2,000 of {visible.length.toLocaleString()}. Filter by key to reach the rest, or take the sync draft, which covers all of them.</p>}
            {!visible.length && <p className="p-4 text-[12px] text-slate-500">No matching differences.</p>}
          </Panel>
          {current && <RowDetail difference={current} columns={result.columns} />}
        </div>}
      </>}
    </>}
  </div>;
}

function EndpointPicker({ label, value, onChange, schemas }: { label: string; value: Endpoint; onChange: (v: Endpoint) => void; schemas: SchemaNode[] }) {
  const { data: connections = [] } = useConnections();
  const { data: databases = [] } = useQuery({ queryKey: ["databases", value.connection], queryFn: () => listDatabases(value.connection), enabled: !!value.connection });
  const schema = schemas.find((s) => s.name === value.schema) ?? schemas[0];
  return <Panel className="space-y-2 p-3">
    <h2 className="text-[13px] font-medium">{label}</h2>
    <div className="grid gap-2 sm:grid-cols-4">
      <Field label="Connection">
        <Select value={value.connection} onChange={(event) => onChange({ connection: event.target.value, database: connections.find((c) => c.id === event.target.value)?.database ?? "", schema: "", table: "" })}>
          <option value="">Choose connection</option>
          {connections.filter((c) => !unsupportedEngines.has(c.engine as string)).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
        </Select>
      </Field>
      <Field label="Database">
        <Select disabled={!value.connection} value={value.database} onChange={(event) => onChange({ ...value, database: event.target.value, schema: "", table: "" })}>
          {[...new Set([value.database, ...databases])].map((d) => <option key={d} value={d}>{d || "Default database"}</option>)}
        </Select>
      </Field>
      <Field label="Schema">
        <Select disabled={!schemas.length} value={value.schema || schemas[0]?.name || ""} onChange={(event) => onChange({ ...value, schema: event.target.value, table: "" })}>
          {schemas.map((s) => <option key={s.name} value={s.name}>{s.name}</option>)}
        </Select>
      </Field>
      <Field label="Table">
        <Select disabled={!schema?.tables.length} value={value.table} onChange={(event) => onChange({ ...value, table: event.target.value })}>
          <option value="">Choose table</option>
          {(schema?.tables ?? []).map((t) => <option key={t.name} value={t.name}>{t.name}</option>)}
        </Select>
      </Field>
    </div>
  </Panel>;
}

function cellDisplay(value: unknown): string {
  if (value === null || value === undefined) return "NULL";
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

function RowDetail({ difference: d, columns }: { difference: RowDifference; columns: string[] }) {
  return <Panel className="flex min-h-0 flex-col overflow-auto">
    <div className="flex items-center justify-between border-b border-slate-200 p-3 dark:border-slate-800">
      <span className="font-mono text-[13px] font-medium">{d.key.map(cellDisplay).join(" · ")}</span>
      <span className="text-[12px] text-slate-500">{d.status === "add" ? "Missing in target" : d.status === "remove" ? "Only in target" : `${d.columns.length} column${d.columns.length === 1 ? "" : "s"} differ`}</span>
    </div>
    <div className="min-h-0 flex-1 overflow-auto">
      <table className="min-w-full text-left text-[12px]">
        <thead className="sticky top-0 bg-[#f3f4f6] text-slate-500 dark:bg-slate-900 dark:text-slate-400">
          <tr><th className="px-3 py-2 font-medium">Column</th><th className="px-3 py-2 font-medium">Source</th><th className="px-3 py-2 font-medium">Target</th></tr>
        </thead>
        <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
          {columns.map((name, index) => {
            const changed = d.columns.includes(index);
            return <tr key={name} className={changed ? "bg-amber-50/70 dark:bg-amber-500/10" : ""}>
              <td className="px-3 py-1.5 font-medium text-slate-600 dark:text-slate-300">{name}</td>
              <td className="px-3 py-1.5 font-mono break-all">{d.source ? cellDisplay(d.source[index]) : <span className="text-slate-400">—</span>}</td>
              <td className="px-3 py-1.5 font-mono break-all">{d.target ? cellDisplay(d.target[index]) : <span className="text-slate-400">—</span>}</td>
            </tr>;
          })}
        </tbody>
      </table>
    </div>
  </Panel>;
}
