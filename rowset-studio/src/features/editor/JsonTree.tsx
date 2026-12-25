import { useState } from "react";
import { Icon } from "../../components/Icon";
import { ExactNumber } from "./cellFormat";

// A long list is laid out in parts, so opening one does not stall the page.
const childStep = 200;

/** A document as a tree that opens and closes; its first two levels start open. */
export default function JsonTree({ value }: { value: object }) {
  return <div role="tree" aria-label="Document" className="font-mono text-xs leading-5 text-slate-700 dark:text-slate-200"><JsonNode value={value} depth={0} /></div>;
}

function JsonNode({ name, value, depth }: { name?: string; value: unknown; depth: number }) {
  const [open, setOpen] = useState(depth < 2);
  const [shown, setShown] = useState(childStep);
  const label = name !== undefined && <span className="mr-1.5 text-sky-700 dark:text-sky-300">{name}<span className="text-slate-400">:</span></span>;
  if (value === null || typeof value !== "object" || value instanceof ExactNumber) {
    return <div role="treeitem" className="whitespace-pre-wrap break-words pl-4">{label}<JsonScalar value={value} /></div>;
  }
  const list = Array.isArray(value);
  const keys = list ? null : Object.keys(value);
  const count = keys ? keys.length : (value as unknown[]).length;
  const child = (index: number) => keys ? (value as Record<string, unknown>)[keys[index]] : (value as unknown[])[index];
  return (
    <div role="treeitem" aria-expanded={open}>
      <button type="button" onClick={() => setOpen(!open)} className="flex items-center rounded text-left hover:bg-slate-100 dark:hover:bg-slate-800">
        <span className="grid w-4 place-items-center text-slate-400"><Icon name={open ? "chevron-down" : "chevron-right"} size={11} /></span>
        {label}
        <span className="text-slate-400">{list ? `[${count}]` : `{${count}}`}</span>
      </button>
      {open && count > 0 && (
        <div role="group" className="ml-2 border-l border-slate-200 pl-2 dark:border-slate-700">
          {Array.from({ length: Math.min(count, shown) }, (_, index) => <JsonNode key={index} name={keys ? keys[index] : String(index)} value={child(index)} depth={depth + 1} />)}
          {count > shown && <button type="button" onClick={() => setShown(shown + childStep)} className="pl-4 text-sky-700 underline underline-offset-2 dark:text-sky-300">Show {Math.min(childStep, count - shown)} more of {count - shown}</button>}
        </div>
      )}
    </div>
  );
}

function JsonScalar({ value }: { value: unknown }) {
  if (value === null) return <span className="italic text-slate-400">null</span>;
  if (typeof value === "string") return <span className="text-emerald-700 dark:text-emerald-300">{JSON.stringify(value)}</span>;
  if (typeof value === "boolean") return <span className="text-violet-700 dark:text-violet-300">{String(value)}</span>;
  return <span className="text-amber-700 dark:text-amber-300">{value instanceof ExactNumber ? value.text : String(value)}</span>;
}
