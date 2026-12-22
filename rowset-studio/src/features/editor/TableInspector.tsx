import { useContext, useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Button, Field, Input, Modal, Select } from "../../components/ui";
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
const cell = "border-b border-slate-100 px-3 py-2 text-left align-top dark:border-slate-800";
const box = "rounded-md border border-slate-200 p-3 dark:border-slate-800";
const secondary = "h-8 rounded-md border border-slate-200 px-3 text-[13px] text-slate-600 hover:bg-slate-50 disabled:opacity-50 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800";
const errorText = (error: unknown) => error instanceof Error ? error.message : String(error);
function bsonScalar(value: unknown): string {
  if (value && typeof value === "object") {
    const bson = value as Record<string, unknown>;
    for (const key of ["$numberInt", "$numberLong", "$numberDouble", "$numberDecimal"]) if (typeof bson[key] === "string") return bson[key];
  }
  return JSON.stringify(value) ?? "";
}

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
  const search = filter.trim().toLowerCase();
  const refreshMetadata = () => {
    setError(""); setRefresh(value => value + 1);
    if (!mongo) {
      setRefreshing(true);
      void getSchema(connectionId, database, true).then(result => queryClient.setQueryData(["schema", connectionId, database ?? ""], result)).catch(error => setError(errorText(error))).finally(() => setRefreshing(false));
    }
  };

  return <Modal title={`${mongo ? "Collection" : view ? "View" : "Table"}: ${schemaName}.${table.name}`} size="xl" onClose={onClose}>
    <div className="mb-4 flex flex-wrap items-center justify-between gap-2 text-xs text-slate-500">
      <span>{engine} · {database || schemaName}{readOnly && " · Read-only"}</span>
      <div className="flex gap-2">
        <button className={secondary} onClick={refreshMetadata} disabled={loading || refreshing || isFetching}>{loading || refreshing || isFetching ? "Refreshing…" : "Refresh metadata"}</button>
        <button className={secondary} onClick={() => openScript(tableSelect(engine, schemaName, table.name, table.columns.map(column => column.name)))}>Open query</button>
      </div>
    </div>
    <div role="tablist" aria-label="Object details" className="mb-4 flex gap-1 border-b border-slate-200 dark:border-slate-800">
      {sections.map(value => <button key={value} role="tab" aria-selected={section === value} onClick={() => { setSection(value); setFilter(""); setPreview(""); setCreating(false); setError(""); }} className={`border-b-2 px-3 py-2 text-[13px] ${section === value ? "border-brand-500 font-medium text-brand-600 dark:text-brand-400" : "border-transparent text-slate-500 hover:text-slate-800 dark:hover:text-slate-200"}`}>{value}{value === "Indexes" && ` (${mongo ? mongoIndexes.length : table.indexes?.length ?? 0})`}</button>)}
    </div>
    {schema?.warnings?.map(warning => <p key={warning} className="mb-2 text-xs text-amber-700 dark:text-amber-400">{warning}</p>)}
    {error && <p role="alert" className="mb-3 text-[13px] text-rose-600 dark:text-rose-400">{error}</p>}
    {section !== "DDL" && <Input aria-label="Filter object details" placeholder={`Filter ${section.toLowerCase()}…`} value={filter} onChange={event => setFilter(event.target.value)} className="mb-3" />}
    {section === "Columns" && canEdit && <div className="mb-3 flex flex-wrap gap-2">
      <button className={secondary} onClick={() => setEditing({ operation: "add-column" })}>Add column SQL…</button>
      <button className={secondary} onClick={() => setEditing({ operation: "rename-table" })}>Rename table SQL…</button>
      <button className={secondary} onClick={() => setEditing({ operation: "drop-table" })}>Drop table SQL…</button>
    </div>}
    {section === "Columns" && <div className="overflow-x-auto"><table className="w-full text-xs"><thead><tr>{["Column", "Type", "Keys / nullability", "Default / generated", "Comment"].map(label => <th key={label} className={cell}>{label}</th>)}</tr></thead><tbody>
      {table.columns.filter(column => `${column.name} ${column.dataType} ${column.comment ?? ""}`.toLowerCase().includes(search)).map(column => <tr key={column.name}><td className={`${cell} font-mono`}>{column.name}</td><td className={cell}>{column.dataType}</td><td className={cell}>{[column.pk && "PRIMARY KEY", column.references && "FOREIGN KEY", column.nullable ? "NULL" : "NOT NULL"].filter(Boolean).join(" · ")}</td><td className={`${cell} whitespace-pre-wrap font-mono`}>{[column.default, column.generated].filter(Boolean).join(" · ") || "—"}</td><td className={cell}>{column.comment || "—"}{canEdit && <div className="mt-2 flex gap-3"><button className="text-xs underline" onClick={() => setEditing({ operation: "rename-column", column: column.name })}>Rename {column.name}…</button><button className="text-xs underline" onClick={() => setEditing({ operation: "drop-column", column: column.name })}>Drop {column.name}…</button></div>}</td></tr>)}
    </tbody></table></div>}
    {section === "References" && <div className="space-y-4 text-xs">
      <section><h3 className="mb-2 font-semibold">Foreign keys from this table</h3>{table.columns.filter(column => column.references && `${column.name} ${column.references}`.toLowerCase().includes(search)).map(column => <p key={column.name} className={`${box} mb-2 font-mono`}>{column.name} → {column.references}</p>)}{!table.columns.some(column => column.references) && <p className="text-slate-500">No foreign keys reported.</p>}</section>
      <section><h3 className="mb-2 font-semibold">Referenced by</h3>{incoming.filter(item => `${item.source} ${item.column} ${item.reference}`.toLowerCase().includes(search)).map(item => <p key={item.key} className={`${box} mb-2 font-mono`}>{item.source}.{item.column} → {item.reference}</p>)}{!incoming.length && <p className="text-slate-500">No incoming references reported.</p>}</section>
    </div>}
    {section === "Schema" && <div className="space-y-3 text-xs">
      {loading && <p className="text-slate-500">Sampling documents…</p>}
      {analysis && <p className="text-slate-500">{analysis.sampled ? `Fields of ${analysis.sampled.toLocaleString()} randomly sampled documents.` : "The collection is empty."}{analysis.truncated && " Only the first 1,000 distinct fields are listed."}</p>}
      {analysis && analysis.sampled > 0 && <div className="overflow-x-auto"><table className="w-full"><thead><tr>{["Field", "Type", "Present in"].map(label => <th key={label} className={cell}>{label}</th>)}</tr></thead><tbody>
        {analysis.fields.filter(field => `${field.path} ${field.types.map(item => item.type).join(" ")}`.toLowerCase().includes(search)).map(field => <tr key={field.path}>
          <td className={`${cell} font-mono`} style={{ paddingLeft: `${0.75 + (field.path.split(".").length - 1)}rem` }}>{field.path}</td>
          <td className={cell}>{fieldTypes(field)}</td>
          <td className={cell}><span className="inline-flex items-center gap-2"><span className="h-1.5 w-16 overflow-hidden rounded bg-slate-100 dark:bg-slate-800"><span className="block h-full bg-brand-500" style={{ width: `${(field.count / analysis.sampled) * 100}%` }} /></span>{fieldPresence(field, analysis.sampled)}</span></td>
        </tr>)}
      </tbody></table></div>}
    </div>}
    {section === "Indexes" && <div className="space-y-3">
      {canManage && <button className={secondary} onClick={() => { setCreating(value => !value); setPreview(""); }}>{creating ? "Close index builder" : "Create index SQL…"}</button>}
      {loading && <p className="text-xs text-slate-500">Loading indexes…</p>}
      {!mongo && (table.indexes ?? []).filter(index => `${index.name} ${index.columns?.join(" ") ?? ""} ${index.includedColumns?.join(" ") ?? ""} ${index.filter ?? ""} ${index.method ?? ""}`.toLowerCase().includes(search)).map(index => <div key={index.name} className={box}>
        <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="font-mono text-[13px] font-medium">{index.name}</h3><span className="text-xs text-slate-500">{index.primary ? "PRIMARY KEY" : index.unique ? "UNIQUE" : "INDEX"}</span></div>
        <p className="mt-2 whitespace-pre-wrap font-mono text-xs">({index.columns?.join(", ") || "Key columns not reported"})</p>
        {!!index.includedColumns?.length && <p className="mt-2 font-mono text-xs">INCLUDE ({index.includedColumns.join(", ")})</p>}
        {index.method && <p className="mt-2 font-mono text-xs">TYPE {index.method}</p>}
        {index.filter && <p className="mt-2 whitespace-pre-wrap font-mono text-xs">WHERE {index.filter}</p>}
        {canManage && !index.primary && (engine !== "sqlite" || !index.name.startsWith("sqlite_autoindex_")) && <button onClick={() => { setCreating(false); setPreview(dropIndexSQL(engine, schemaName, table.name, index.name)); }} className="mt-3 text-xs text-slate-500 underline hover:text-rose-600">Preview DROP INDEX SQL…</button>}
      </div>)}
      {mongo && mongoIndexStats.statsError && mongoIndexes.length > 0 && <p className="text-xs text-slate-500" title={mongoIndexStats.statsError}>Usage and sizes are not shown: the server refused $indexStats for this user (it needs the indexStats privilege).</p>}
      {mongo && mongoIndexes.filter(index => `${index.name} ${JSON.stringify(index.key)}`.toLowerCase().includes(search)).map(index => <div key={index.name} className={box}>
        <div className="flex flex-wrap items-center justify-between gap-2"><h3 className="font-mono text-[13px] font-medium">{index.name}</h3><span className="text-xs text-slate-500">{[index.name === "_id_" ? "PRIMARY" : index.unique && "UNIQUE", index.sparse && "SPARSE", index.hidden && "HIDDEN"].filter(Boolean).join(" · ")}</span></div>
        {mongoIndexStats.stats?.[index.name] && <p className="mt-1 text-xs text-slate-500">{indexUsage(mongoIndexStats.stats[index.name])}</p>}
        <p className="mt-2 whitespace-pre-wrap font-mono text-xs">({Object.entries(index.key).map(([name, value]) => `${JSON.stringify(name)}: ${bsonScalar(value)}`).join(", ")})</p>
        {index.expireAfterSeconds !== undefined && <p className="mt-2 text-xs">TTL: {bsonScalar(index.expireAfterSeconds)} seconds</p>}
        {index.partialFilterExpression !== undefined && <div className="mt-2 text-xs"><span className="font-medium">Partial filter</span><pre className="mt-1 overflow-x-auto whitespace-pre-wrap break-all">{JSON.stringify(index.partialFilterExpression, null, 2)}</pre></div>}
        <details className="mt-3 text-xs text-slate-500"><summary className="cursor-pointer">Full index definition</summary><pre className="mt-2 overflow-x-auto whitespace-pre-wrap break-all">{JSON.stringify(index, null, 2)}</pre></details>
      </div>)}
      {!loading && !error && (mongo ? mongoIndexes.length === 0 : !table.indexes?.length) && <p className="text-xs text-slate-500">No indexes reported. Refresh metadata after changing the table.</p>}
      {creating && <div className={`${box} space-y-3`}>
        <h3 className="text-sm font-semibold">New index</h3>
        <Field label="Index name"><Input value={name} onChange={event => setName(event.target.value)} /></Field>
        <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={unique} onChange={event => setUnique(event.target.checked)} />Unique</label>
        <fieldset><legend className="mb-2 text-xs font-medium">Columns · select in key order</legend><div className="flex flex-wrap gap-x-4 gap-y-2">{table.columns.map(column => <label key={column.name} className="flex items-center gap-2 font-mono text-xs"><input type="checkbox" checked={columns.some(selected => selected.name === column.name)} onChange={event => setColumns(current => event.target.checked ? [...current, { name: column.name, direction: "ASC" }] : current.filter(selected => selected.name !== column.name))} />{column.name}</label>)}</div></fieldset>
        {columns.map((column, position) => <div key={column.name} className="flex items-center gap-2"><span className="min-w-0 flex-1 truncate font-mono text-xs">{position + 1}. {column.name}</span><Select aria-label={`Direction for ${column.name}`} value={column.direction} onChange={event => setColumns(current => current.map(item => item.name === column.name ? { ...item, direction: event.target.value as "ASC" | "DESC" } : item))} className="w-24"><option>ASC</option><option>DESC</option></Select><button aria-label={`Move ${column.name} up`} disabled={position === 0} onClick={() => moveColumn(position, -1)} className="px-2 disabled:opacity-30">↑</button><button aria-label={`Move ${column.name} down`} disabled={position === columns.length - 1} onClick={() => moveColumn(position, 1)} className="px-2 disabled:opacity-30">↓</button></div>)}
        {validation && <p className="text-xs text-slate-500">{validation}</p>}
      </div>}
    </div>}
    {(section === "DDL" || preview || generated) && <div className="mt-4 space-y-3"><SqlCode sql={section === "DDL" ? ddl || "-- Loading…" : generated || preview} className="max-h-[45vh] overflow-auto rounded-md border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-slate-900" /><div className="flex items-center justify-between gap-3"><span className="text-xs text-slate-500">Open the script in a new query tab to review and run it.</span><Button disabled={section === "DDL" ? !ddl || loading || !!error : !generated && !preview} onClick={() => openScript(section === "DDL" ? ddl : generated || preview)}>Open script in editor</Button></div></div>}
    {editing && <SchemaEditor connectionId={connectionId} database={database} schemaName={schemaName} table={table.name} column={editing.column} operation={editing.operation} onOpened={onClose} onClose={() => setEditing(null)} />}
  </Modal>;
}
