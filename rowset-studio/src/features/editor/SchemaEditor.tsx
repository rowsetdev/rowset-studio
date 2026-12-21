import { useContext, useEffect, useState } from "react";
import { Button, Field, Input, Modal, Select } from "../../components/ui";
import { SchemaActions } from "./schemaActions";
import { schemaScript, type SchemaColumnDraft, type SchemaOperation } from "./api";
import SqlCode from "./SqlCode";

const operations: Record<SchemaOperation, string> = { "create-table": "Create table", "add-column": "Add column", "rename-table": "Rename table", "rename-column": "Rename column", "drop-table": "Drop table", "drop-column": "Drop column" };
const types = ["TEXT", "INTEGER", "BIGINT", "BOOLEAN", "VARCHAR(255)", "DECIMAL(18,2)", "REAL", "DOUBLE", "DATE", "TIMESTAMP", "UUID", "JSON", "BLOB"];
const freshColumn = (): SchemaColumnDraft => ({ name: "", type: "TEXT", nullable: true });

export default function SchemaEditor({ connectionId, database, schemaName = "", table = "", column = "", operation, onClose, onOpened }: {
  connectionId: string; database?: string; schemaName?: string; table?: string; column?: string; operation: SchemaOperation; onClose: () => void; onOpened?: () => void;
}) {
  const action = useContext(SchemaActions);
  const [schema, setSchema] = useState(schemaName);
  const [name, setName] = useState(table);
  const [newName, setNewName] = useState("");
  const [columns, setColumns] = useState<SchemaColumnDraft[]>([freshColumn()]);
  const [sql, setSQL] = useState("");
  const [preparedFor, setPreparedFor] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const create = operation === "create-table", adding = operation === "add-column";
  const rename = operation === "rename-table" || operation === "rename-column";
  const destructive = operation === "drop-table" || operation === "drop-column";
  const input = JSON.stringify({ operation, schema, table: name, name: column, newName, ...((create || adding) ? { columns } : {}) });
  useEffect(() => {
    const controller = new AbortController();
    let current = true;
    setSQL(""); setError("");
    if (!name.trim() || rename && !newName.trim() || (create || adding) && columns.some(item => !item.name.trim())) { setLoading(false); return; }
    setLoading(true);
    const timer = setTimeout(() => {
      void schemaScript(connectionId, JSON.parse(input), controller.signal)
        .then(result => { if (current) { setSQL(result.sql); setPreparedFor(input); } })
        .catch(error => { if (current) setError(error instanceof Error ? error.message : String(error)); })
        .finally(() => { if (current) setLoading(false); });
    }, 180);
    return () => { current = false; clearTimeout(timer); controller.abort(); };
    // input includes every editable field; no metadata or database writes occur here.
  }, [connectionId, input, name, newName, rename, create, adding, columns]);
  useEffect(() => {
    const close = (event: KeyboardEvent) => { if (event.key === "Escape" && !document.querySelector('[data-rowset-dropdown-open="true"]')) { event.stopImmediatePropagation(); onClose(); } };
    document.addEventListener("keydown", close, true);
    return () => document.removeEventListener("keydown", close, true);
  }, [onClose]);
  const ready = !!sql && preparedFor === input && !loading;
  const updateColumn = (index: number, patch: Partial<SchemaColumnDraft>) => setColumns(current => current.map((item, position) => position === index ? { ...item, ...patch } : item));
  return <Modal title={operations[operation]} size="xl" onClose={onClose}>
    <p className="mb-4 text-xs text-slate-500">{database} · Prepare SQL, then review and run it in a query tab.</p>
    <div className="grid grid-cols-2 gap-3">
      <Field label="Schema"><Input aria-label="Schema name" value={schema} disabled={!create} placeholder="Default schema" onChange={event => setSchema(event.target.value)} /></Field>
      <Field label="Table"><Input aria-label="Table name" value={name} disabled={!create} autoFocus={create} onChange={event => setName(event.target.value)} /></Field>
      {column && <p className="col-span-2 font-mono text-xs">Column: {column}</p>}
      {rename && <Field label="New name" className="col-span-2"><Input aria-label="New name" autoFocus value={newName} onChange={event => setNewName(event.target.value)} /></Field>}
    </div>
    {(create || adding) && <div className="mt-4 space-y-3">
      {columns.map((item, index) => <fieldset key={index} className="rounded-md border border-slate-200 p-3 dark:border-slate-800"><legend className="px-1 text-xs">Column {index + 1}</legend>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Column name"><Input aria-label={`Column ${index + 1} name`} value={item.name} onChange={event => updateColumn(index, { name: event.target.value })} /></Field>
          <Field label="Type"><Select aria-label={`Column ${index + 1} type`} value={item.type} onChange={event => updateColumn(index, { type: event.target.value })}>{types.map(type => <option key={type}>{type}</option>)}</Select></Field>
          <Field label="Type / size"><Input aria-label={`Column ${index + 1} type expression`} value={item.type} onChange={event => updateColumn(index, { type: event.target.value })} /></Field>
          <Field label="Default SQL (optional)"><Input aria-label={`Column ${index + 1} default`} value={item.default ?? ""} placeholder="e.g. 'new', 0, CURRENT_TIMESTAMP" onChange={event => updateColumn(index, { default: event.target.value })} /></Field>
          <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={item.nullable && !item.primary} disabled={item.primary} onChange={event => updateColumn(index, { nullable: event.target.checked })} />Allow NULL</label>
          {create && <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={!!item.primary} onChange={event => updateColumn(index, { primary: event.target.checked })} />Primary key</label>}
        </div>
        {create && columns.length > 1 && <button className="mt-3 text-xs text-slate-500 underline" onClick={() => setColumns(current => current.filter((_, position) => position !== index))}>Remove column {index + 1}</button>}
      </fieldset>)}
      {create && <button className="text-xs text-brand-600 underline" disabled={columns.length >= 100} onClick={() => setColumns(current => [...current, freshColumn()])}>Add another column</button>}
    </div>}
    {destructive && <p className="mt-4 text-xs text-amber-700 dark:text-amber-400">This script removes {operation === "drop-table" ? "the table and its data" : "the column and its values"}. Existing database policies apply when you run it.</p>}
    {(adding || destructive) && <p className="mt-3 text-xs text-slate-500">Existing rows, constraints and dependent objects may require additional changes. Review the script before running.</p>}
    {error && <p role="alert" className="mt-3 text-xs text-rose-600">{error}</p>}
    {ready && <SqlCode sql={sql} className="mt-4 max-h-64 overflow-auto rounded-md bg-slate-50 p-3 dark:bg-slate-900" />}
    <div className="mt-4 flex justify-end gap-2"><Button disabled={!ready} onClick={() => { action({ connectionId, database, sql }); onClose(); onOpened?.(); }}>{loading ? "Preparing…" : "Open script in editor"}</Button></div>
  </Modal>;
}
