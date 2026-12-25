import { dateText, digitGroups } from "./cellFormat";
import { cellPreview } from "./cellText";

const mark = "rounded-sm border border-slate-300/70 bg-white px-1 text-[0.85em] italic text-slate-400 dark:border-slate-600 dark:bg-slate-900 dark:text-slate-400";

/** One value of a result, as the grid shows it. */
export default function CellValue({ value, type, grouped = false }: { value: unknown; type?: string; grouped?: boolean }) {
  if (value === null || value === undefined) return <span className={mark}>NULL</span>;
  if (value === "") return <span title="An empty text, which is not NULL" className={`${mark} not-italic`}>empty</span>;
  if (typeof value === "boolean") {
    return <span role="img" aria-label={String(value)} title={String(value)} className={value ? "text-emerald-600 dark:text-emerald-400" : "text-rose-500 dark:text-rose-400"}>{value ? "✓" : "✗"}</span>;
  }
  const number = grouped ? digitGroups(value) : null;
  // The gaps are margins, not characters: selected text stays a plain number.
  if (number) return <span data-testid="grouped-number">{number.sign}{number.groups.map((digits, index) => <span key={index} className={index ? "ml-[0.28em]" : undefined}>{digits}</span>)}{number.rest}</span>;
  return <>{dateText(value, type) ?? cellPreview(value)}</>;
}
