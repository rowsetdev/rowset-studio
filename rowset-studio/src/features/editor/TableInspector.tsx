import { useContext, useEffect, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Badge, Button, Field, Input, Modal, SecondaryButton, Select } from "../../components/ui";
import { Icon, type IconName } from "../../components/Icon";
import { useEngineCapabilities } from "../../lib/instance";
import { collectionIndexes, collectionSchema, getSchema, objectDDL, type MongoIndexInfo, type TableInfo } from "./api";
import { createIndexSQL, dropIndexSQL, supportsIndexSQL } from "./indexSQL";
import { SchemaActions, tableSelect } from "./schemaActions";
import { useSchema } from "./useEditor";
import { formatDefinition } from "./ddlFormat";
import SqlCode from "./SqlCode";
import SchemaEditor from "./SchemaEditor";
import type { SchemaOperation } from "./api";
import { fieldPresence, fieldTypes, indexUsage, type MongoIndexStat, type MongoSchemaAnalysis } from "./mongoSchema";

type Section = "Columns" | "Schema" | "Indexes" | "References" | "DDL";
type IndexColumn = { name: string; direction: "ASC" | "DESC" };
const cell = "px-3 py-1.5 align-top";
const head = "sticky top-0 z-10 whitespace-nowrap border-b border-slate-200 bg-slate-50 px-3 py-2 font-medium text-slate-500 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-400";
const frame = "overflow-auto rounded-md border border-slate-200 dark:border-slate-800";
const quiet = "text-slate-400 dark:text-slate-500";
const box = "rounded-md border border-slate-200 p-3 dark:border-slate-800";
const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);
function bsonScalar(value: unknown): string {
  if (value && typeof value === "object") {
    const bson = value as Record<string, unknown>;
    for (const key of ["$numberInt", "$numberLong", "$numberDouble", "$numberDecimal"]) if (typeof bson[key] === "string") return bson[key];
  }
  return JSON.stringify(value) ?? "";
}

function Grid({ label, columns, children }: { label: string; columns: string[]; children: ReactNode }) {
  return <div className={`${frame} max-h-full`}><table aria-label={label} className="w-full text-left text-[12px] text-slate-700 dark:text-slate-300">
    <thead><tr>{columns.map((column, index) => <th key={column || index} className={head}>{column}</th>)}</tr></thead>
    <tbody className="divide-y divide-slate-100 [&>tr:hover]:bg-slate-50 dark:divide-slate-800 dark:[&>tr:hover]:bg-slate-900/60">{children}</tbody>
  </table></div>;
}
const Empty = ({ children }: { children: ReactNode }) => <p className="rounded-md border border-dashed border-slate-200 p-6 text-center text-[13px] text-slate-500 dark:border-slate-800">{children}</p>;
const RowButton = ({ icon, label, onClick }: { icon: IconName; label: string; onClick: () => void }) => <button type="button" title={label} aria-label={label} onClick={onClick} className="rounded p-1 text-slate-400 transition hover:bg-slate-200 hover:text-slate-800 dark:hover:bg-slate-700 dark:hover:text-slate-100"><Icon name={icon} size={13} /></button>;

export default function TableInspector({ engine, schemaName, table, connectionId, database, readOnly, view, initialSection = "Columns", onClose }: {
  engine: string; schemaName: string; table: TableInfo; connectionId: string; database?: string; readOnly: boolean; view: boolean; initialSection?: "Columns" | "Indexes"; onClose: () => void;
}) {
  const action = useContext(SchemaActions);
  const queryClient = useQueryClient();
  const capabilities = useEngineCapabilities(engine);
  const mongo = engine === "mongodb";
  const [editing, setEditing] = useState<{ operation: SchemaOperation; column?: string } | null>(null);
  const canEdit = capabilities.schemaScripts && !readOnly && !view;
  const [section, setSection] = useState<Section>(mongo && initialSection === "Columns" ? "Schema" : initialSection);
  const [filter, setFilter] = useState("");
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState(`${table.name}_idx`);
  const [columns, setColumns] = useState<IndexColumn[]>([]);
  const [unique, setUnique] = useState(false);
  const [preview, setPreview] = useState("");
  const [ddl, setDDL] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [mongoIndexes, setMongoIndexes] = useState<MongoIndexInfo[]>([]);
  const [mongoIndexStats, setMongoIndexStats] = useState<{ stats?: Record<string, MongoIndexStat>; statsError?: string }>({});
  const [analysis, setAnalysis] = useState<MongoSchemaAnalysis | null>(null);
  const { data: schema, isFetching } = useSchema(connectionId, database);
  const canManage = capabilities.indexScripts && !readOnly && !view && supportsIndexSQL(engine);
  const sections: Section[] = mongo ? ["Schema", "Indexes"] : ["Columns", "Indexes", "References", ...(capabilities.ddl ? ["DDL" as const] : [])];
  useEffect(() => {
    const controller = new AbortController();
    const close = (event: KeyboardEvent) => {
      if (!editing && event.key === "Escape" && !document.querySelector('[data-rowset-dropdown-open="true"], [role="menu"]')) onClose();
    };
    document.addEventListener("keydown", close, { signal: controller.signal });
    return () => controller.abort();
  }, [onClose, editing]);
  useEffect(() => {
    if (!mongo && section !== "DDL") { setLoading(false); return; }
    const controller = new AbortController();
    let alive = true;
    setLoading(true); setError("");
    const task = mongo
      ? Promise.all([
        collectionIndexes(connectionId, database, table.name, controller.signal).then(({ indexes, stats, statsError }) => { if (alive) { setMongoIndexes(indexes); setMongoIndexStats({ stats, statsError }); } }),
        section === "Schema" ? collectionSchema(connectionId, database, table.name, controller.signal).then(result => { if (alive) setAnalysis(result); }) : undefined,
      ])
      : objectDDL(connectionId, { database, schema: schemaName, kind: view ? "view" : "table", name: table.name }).then(text => { if (alive) setDDL(formatDefinition(text, engine)); });
    void task.catch(error => { if (alive) setError(errorText(error)); }).finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; controller.abort(); };
  }, [mongo, section, connectionId, database, schemaName, table.name, view, engine, refresh]);

  const openScript = (sql: string) => { action({ connectionId, database, sql }); onClose(); };
  const incoming = (schema?.schemas ?? []).flatMap(owner => (owner.tables ?? []).flatMap(source => source.columns.filter(column => column.references && table.columns.some(target => column.references === `${schemaName}.${table.name}.${target.name}`)).map(column => ({ key: JSON.stringify([owner.name, source.name, column.name]), source: `${owner.name}.${source.name}`, column: column.name, reference: column.references }))));
  let generated = "", validation = "";
  if (creating) {
    try {
      if ((table.indexes ?? []).some(index => index.name === name.trim())) throw new Error("An index with this name is already listed on the table.");
      if (columns.some(column => !table.columns.some(available => available.name === column.name))) throw new Error("A selected column is no longer available. Refresh the selection.");
      generated = createIndexSQL(engine, schemaName, table.name, name, columns, unique);
    } catch (error) { validation = errorText(error); }
  }
  const moveColumn = (position: number, direction: number) => setColumns(current => {
    const result = [...current];
    [result[position], result[position + direction]] = [result[position + direction], result[position]];
    return result;
  });
  // Only an index type other than the engine's default is reported.
  const showMethod = (table.indexes ?? []).some(index => index.method);
  const search = filter.trim().toLowerCase();
  const refreshMetadata = () => {
    setError(""); setRefresh(value => value + 1);
    if (!mongo) {
      setRefreshing(true);
      void getSchema(connectionId, database, true).then(result => queryClient.setQueryData(["schema", connectionId, database ?? ""], result)).catch(error => setError(errorText(error))).finally(() => setRefreshing(false));
    }
  };

  return <Modal title={`${mongo ? "Collection" : view ? "View" : "Table"}: ${schemaName}.${table.name}`} size="xl" onClose={onClose}>
    {/* One height for every tab, so switching does not resize the dialog, and
        the definition fills it. */}
    <div className="flex h-[72dvh] min-h-0 flex-col">
    <div className="mb-2 flex shrink-0 flex-wrap items-center justify-between gap-2 text-xs text-slate-500">
      <span>{engine} · {database || schemaName}{readOnly && " · Read-only"}</span>
      <div className="flex gap-2">
        <SecondaryButton onClick={refreshMetadata} disabled={loading || refreshing || isFetching}>{loading || refreshing || isFetching ? "Refreshing…" : "Refresh metadata"}</SecondaryButton>
        <SecondaryButton onClick={() => openScript(tableSelect(engine, schemaName, table.name, table.columns.map(column => column.name)))}>Open query</SecondaryButton>
      </div>
    </div>
    <div role="tablist" aria-label="Object details" className="mb-3 flex shrink-0 gap-1 overflow-x-auto border-b border-slate-200 dark:border-slate-800">
      {sections.map(value => <button key={value} role="tab" aria-selected={section === value} onClick={() => { setSection(value); setFilter(""); setPreview(""); setCreating(false); setError(""); }} className={`border-b-2 px-3 py-2 text-[13px] ${section === value ? "border-brand-500 font-medium text-brand-600 dark:text-brand-400" : "border-transparent text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"}`}>{value}{value === "Indexes" && ` (${mongo ? mongoIndexes.length : table.indexes?.length ?? 0})`}</button>)}
    </div>
    {schema?.warnings?.map(warning => <p key={warning} className="mb-2 text-xs text-amber-700 dark:text-amber-400">{warning}</p>)}
    {error && <p role="alert" className="mb-3 text-[13px] text-rose-600 dark:text-rose-400">{error}</p>}
    {section !== "DDL" && <div className="mb-3 flex shrink-0 flex-wrap items-center gap-2">
      <Input aria-label="Filter object details" placeholder={`Filter ${section.toLowerCase()}…`} value={filter} onChange={event => setFilter(event.target.value)} className="!w-auto min-w-40 flex-1" />
      {section === "Columns" && canEdit && <>
        <SecondaryButton onClick={() => setEditing({ operation: "add-column" })}>Add column SQL…</SecondaryButton>
        <SecondaryButton onClick={() => setEditing({ operation: "rename-table" })}>Rename table SQL…</SecondaryButton>
        <SecondaryButton onClick={() => setEditing({ operation: "drop-table" })}>Drop table SQL…</SecondaryButton>
      </>}
      {section === "Indexes" && canManage && <SecondaryButton onClick={() => { setCreating(value => !value); setPreview(""); }}>{creating ? "Close index builder" : "Create index SQL…"}</SecondaryButton>}
    </div>}
    <div className="min-h-0 flex-1 overflow-y-auto">
    {section === "Columns" && <Grid label="Columns" columns={["Column", "Type", "Nullable", "Default", "Comment", ...(canEdit ? [""] : [])]}>
      {table.columns.filter(column => `${column.name} ${column.dataType} ${column.comment ?? ""}`.toLowerCase().includes(search)).map(column => <tr key={column.name}>
        <td className={`${cell} font-mono text-slate-900 dark:text-slate-100`}><span className="inline-flex flex-wrap items-center gap-1.5">{column.name}{column.pk && <Badge tone="warn">PK</Badge>}{column.references && <span title={`References ${column.references}`}><Badge tone="info">FK</Badge></span>}</span></td>
        <td className={`${cell} font-mono`}>{column.dataType}</td>
        <td className={cell}>{column.nullable ? "Yes" : <span className={quiet}>No</span>}</td>
        <td className={`${cell} max-w-72 whitespace-pre-wrap break-words font-mono`}>{[column.default, column.generated].filter(Boolean).join(" · ") || <span className={quiet}>—</span>}</td>
        <td className={`${cell} max-w-72 break-words`}>{column.comment || <span className={quiet}>—</span>}</td>
        {canEdit && <td className={`${cell} whitespace-nowrap text-right`}><RowButton icon="pencil" label={`Rename ${column.name}…`} onClick={() => setEditing({ operation: "rename-column", column: column.name })} /><RowButton icon="close" label={`Drop ${column.name}…`} onClick={() => setEditing({ operation: "drop-column", column: column.name })} /></td>}
      </tr>)}
    </Grid>}
    {section === "References" && <div className="space-y-4">
      <section><h3 className="mb-2 text-[13px] font-medium text-slate-900 dark:text-slate-100">This table points to</h3>{table.columns.some(column => column.references)
        ? <Grid label="Foreign keys from this table" columns={["Column", "References"]}>{table.columns.filter(column => column.references && `${column.name} ${column.references}`.toLowerCase().includes(search)).map(column => <tr key={column.name}><td className={`${cell} font-mono text-slate-900 dark:text-slate-100`}>{column.name}</td><td className={`${cell} font-mono`}>{column.references}</td></tr>)}</Grid>
        : <Empty>No foreign keys reported.</Empty>}</section>
      <section><h3 className="mb-2 text-[13px] font-medium text-slate-900 dark:text-slate-100">Referenced by</h3>{incoming.length
        ? <Grid label="Referenced by" columns={["Table", "Column", "References"]}>{incoming.filter(item => `${item.source} ${item.column} ${item.reference}`.toLowerCase().includes(search)).map(item => <tr key={item.key}><td className={`${cell} font-mono text-slate-900 dark:text-slate-100`}>{item.source}</td><td className={`${cell} font-mono`}>{item.column}</td><td className={`${cell} font-mono`}>{item.reference}</td></tr>)}</Grid>
        : <Empty>No incoming references reported.</Empty>}</section>
    </div>}
    {section === "Schema" && <div className="space-y-3 text-xs">
      {loading && <p className="text-slate-500">Sampling documents…</p>}
      {analysis && <p className="text-slate-500">{analysis.sampled ? `Fields of ${analysis.sampled.toLocaleString()} randomly sampled documents.` : "The collection is empty."}{analysis.truncated && " Only the first 1,000 distinct fields are listed."}</p>}
      {analysis && analysis.sampled > 0 && <Grid label="Fields" columns={["Field", "Type", "Present in"]}>
        {analysis.fields.filter(field => `${field.path} ${field.types.map(item => item.type).join(" ")}`.toLowerCase().includes(search)).map(field => <tr key={field.path}>
          <td className={`${cell} font-mono`} style={{ paddingLeft: `${0.75 + (field.path.split(".").length - 1)}rem` }}>{field.path}</td>
          <td className={cell}>{fieldTypes(field)}</td>
          <td className={cell}><span className="inline-flex items-center gap-2"><span className="h-1.5 w-16 overflow-hidden rounded bg-slate-100 dark:bg-slate-800"><span className="block h-full bg-brand-500" style={{ width: `${(field.count / analysis.sampled) * 100}%` }} /></span>{fieldPresence(field, analysis.sampled)}</span></td>
        </tr>)}
      </Grid>}
    </div>}
    {section === "Indexes" && <div className="space-y-3">
      {loading && <p className="text-xs text-slate-500">Loading indexes…</p>}
      {!mongo && !!table.indexes?.length && !creating && <Grid label="Indexes" columns={["Index", "Columns", "Kind", ...(showMethod ? ["Type"] : []), "Details", ...(canManage ? [""] : [])]}>
        {table.indexes.filter(index => `${index.name} ${index.columns?.join(" ") ?? ""} ${index.includedColumns?.join(" ") ?? ""} ${index.filter ?? ""} ${index.method ?? ""}`.toLowerCase().includes(search)).map(index => <tr key={index.name}>
          <td className={cell}><h3 className="break-all font-mono text-slate-900 dark:text-slate-100">{index.name}</h3></td>
          <td className={`${cell} font-mono`}>({index.columns?.join(", ") || "Key columns not reported"})</td>
          <td className={cell}>{index.primary ? <Badge tone="warn">Primary key</Badge> : index.unique ? <Badge tone="info">Unique</Badge> : <Badge>Index</Badge>}</td>
          {showMethod && <td className={`${cell} font-mono`}>{index.method || <span className={quiet}>—</span>}</td>}
          <td className={`${cell} max-w-80 break-words font-mono`}>{!!index.includedColumns?.length && <p>INCLUDE ({index.includedColumns.join(", ")})</p>}{index.filter && <p className="whitespace-pre-wrap">WHERE {index.filter}</p>}{!index.includedColumns?.length && !index.filter && <span className={quiet}>—</span>}</td>
          {canManage && <td className={`${cell} whitespace-nowrap text-right`}>{!index.primary && (engine !== "sqlite" || !index.name.startsWith("sqlite_autoindex_")) && <RowButton icon="close" label="Preview DROP INDEX SQL…" onClick={() => { setCreating(false); setPreview(dropIndexSQL(engine, schemaName, table.name, index.name)); }} />}</td>}
        </tr>)}
      </Grid>}
      {mongo && mongoIndexStats.statsError && mongoIndexes.length > 0 && <p className="text-xs text-slate-500" title={mongoIndexStats.statsError}>Usage and sizes are not shown: the server refused $indexStats for this user (it needs the indexStats privilege).</p>}
      {mongo && mongoIndexes.filter(index => `${index.name} ${JSON.stringify(index.key)}`.toLowerCase().includes(search)).map(index => <div key={index.name} className={box}>
        <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="font-mono text-[13px] font-medium">{index.name}</h3><span className="text-xs text-slate-500">{[index.name === "_id_" ? "PRIMARY" : index.unique && "UNIQUE", index.sparse && "SPARSE", index.hidden && "HIDDEN"].filter(Boolean).join(" · ")}</span></div>
        {mongoIndexStats.stats?.[index.name] && <p className="mt-1 text-xs text-slate-500">{indexUsage(mongoIndexStats.stats[index.name])}</p>}
        <p className="mt-2 whitespace-pre-wrap font-mono text-xs">({Object.entries(index.key).map(([name, value]) => `${JSON.stringify(name)}: ${bsonScalar(value)}`).join(", ")})</p>
        {index.expireAfterSeconds !== undefined && <p className="mt-2 text-xs">TTL: {bsonScalar(index.expireAfterSeconds)} seconds</p>}
        {index.partialFilterExpression !== undefined && <div className="mt-2 text-xs"><span className="font-medium">Partial filter</span><pre className="mt-1 overflow-x-auto whitespace-pre-wrap break-all">{JSON.stringify(index.partialFilterExpression, null, 2)}</pre></div>}
        <details className="mt-3 text-xs text-slate-500"><summary className="cursor-pointer">Full index definition</summary><pre className="mt-2 overflow-x-auto whitespace-pre-wrap break-all">{JSON.stringify(index, null, 2)}</pre></details>
      </div>)}
      {!loading && !error && (mongo ? mongoIndexes.length === 0 : !table.indexes?.length) && !creating && <Empty>No indexes reported. Refresh metadata after changing the table.</Empty>}
      {creating && <div className={`${box} space-y-3`}>
        <h3 className="text-sm font-semibold">New index</h3>
        <Field label="Index name"><Input value={name} onChange={event => setName(event.target.value)} /></Field>
        <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={unique} onChange={event => setUnique(event.target.checked)} />Unique</label>
        <fieldset><legend className="mb-2 text-xs font-medium">Columns · select in key order</legend><div className="flex flex-wrap gap-x-4 gap-y-2">{table.columns.map(column => <label key={column.name} className="flex items-center gap-2 font-mono text-xs"><input type="checkbox" checked={columns.some(selected => selected.name === column.name)} onChange={event => setColumns(current => event.target.checked ? [...current, { name: column.name, direction: "ASC" }] : current.filter(selected => selected.name !== column.name))} />{column.name}</label>)}</div></fieldset>
        {columns.map((column, position) => <div key={column.name} className="flex items-center gap-2"><span className="min-w-0 flex-1 truncate font-mono text-xs">{position + 1}. {column.name}</span><Select aria-label={`Direction for ${column.name}`} value={column.direction} onChange={event => setColumns(current => current.map(item => item.name === column.name ? { ...item, direction: event.target.value as "ASC" | "DESC" } : item))} className="w-24"><option>ASC</option><option>DESC</option></Select><button aria-label={`Move ${column.name} up`} disabled={position === 0} onClick={() => moveColumn(position, -1)} className="px-2 disabled:opacity-30">↑</button><button aria-label={`Move ${column.name} down`} disabled={position === columns.length - 1} onClick={() => moveColumn(position, 1)} className="px-2 disabled:opacity-30">↓</button></div>)}
        {validation && <p className="text-xs text-slate-500">{validation}</p>}
      </div>}
    </div>}
    {section === "DDL" && <SqlCode sql={ddl || (error ? "" : "-- Loading…")} className="h-full rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-900" />}
    </div>
    {(section === "DDL" || preview || generated) && <div className="mt-3 shrink-0 space-y-2">
      {section !== "DDL" && <SqlCode sql={generated || preview} className="max-h-[20vh] rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-900" />}
      <div className="flex flex-wrap items-center justify-between gap-2"><span className="text-xs text-slate-500">Open the script in a new query tab to review and run it.</span><Button disabled={section === "DDL" ? !ddl || loading || !!error : !generated && !preview} onClick={() => openScript(section === "DDL" ? ddl : generated || preview)}>Open script in editor</Button></div>
    </div>}
    </div>
    {editing && <SchemaEditor connectionId={connectionId} database={database} schemaName={schemaName} table={table.name} column={editing.column} operation={editing.operation} onOpened={onClose} onClose={() => setEditing(null)} />}
  </Modal>;
}
