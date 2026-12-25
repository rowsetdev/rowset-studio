import { useEffect, useMemo, useState } from "react";
import { Button, Modal, SegTabs } from "../../components/ui";
import { dateHint, parseDocument } from "./cellFormat";
import { formatXml, isXmlColumn } from "./gridLayout";
import JsonTree from "./JsonTree";

/** One value in full: a document as a tree or its text, anything else as text. */
export default function CellInspector({ column, value, type, onClose }: { column: string; value: unknown; type?: string; onClose: () => void }) {
  const tree = useMemo(() => parseDocument(value), [value]);
  const [view, setView] = useState<"tree" | "text">("tree");
  const [copied, setCopied] = useState("");
  const hint = dateHint(value, type);
  // Nothing is typed here, so Escape has nothing to lose.
  useEffect(() => {
    const close = (event: KeyboardEvent) => { if (event.key === "Escape") onClose(); };
    window.addEventListener("keydown", close);
    return () => window.removeEventListener("keydown", close);
  }, [onClose]);
  const copy = () => void navigator.clipboard.writeText(rawText(value)).then(() => setCopied("Copied"), () => setCopied("Clipboard unavailable; select and copy the text above."));
  return (
    <Modal title={`Cell ${column}`} onClose={onClose} closeOnBackdrop size="xl" footer={<>
      <span role="status" className="mr-auto text-xs text-slate-500">{copied}</span>
      <Button onClick={copy}>Copy value</Button>
    </>}>
      {hint && <p className="mb-2 text-xs text-slate-500">{hint}</p>}
      {tree && <SegTabs className="mb-2" value={view} onChange={setView} tabs={[{ value: "tree", label: "Tree" }, { value: "text", label: "Text" }]} />}
      {tree && view === "tree"
        ? <div className="h-80 overflow-auto rounded border border-slate-200 p-2 dark:border-slate-700"><JsonTree value={tree} /></div>
        : <textarea readOnly aria-label="Value" className="h-80 w-full rounded border border-slate-200 bg-transparent p-2 font-mono text-xs dark:border-slate-700" value={readableText(value)} />}
    </Modal>
  );
}

/** The value as it is stored; a document the engine sent as an object is laid out. */
function rawText(value: unknown): string {
  if (value == null) return "NULL";
  return typeof value === "object" ? JSON.stringify(value, null, 2) : String(value);
}

// XML is stored on one line and laid out here for reading.
function readableText(value: unknown): string {
  return typeof value === "string" && isXmlColumn(undefined, value) ? formatXml(value) : rawText(value);
}
