import { quoteIdentifier, sqlLiteral, type ColumnOrigin } from "./rowEdits.ts";

export interface ExportResult { columns: string[]; rows: unknown[][]; columnTypes?: string[]; columnOrigins?: (ColumnOrigin | null)[] }

// Duplicate labels remain separate columns; JSON consumers can map values by
// ordinal, including joins that return two columns named "id".
export function resultJSON(result: ExportResult): string {
  return JSON.stringify({ columns: result.columns, columnTypes: result.columnTypes, rows: result.rows }, null, 2);
}

export function csvCell(value: unknown): string {
  if (value === null || value === undefined) return "";
  let s = typeof value === "object" ? JSON.stringify(value) : String(value);
  // Spreadsheet-safe default for text from databases. Numeric values retain
  // their numeric representation; text beginning with formula markers is escaped.
  if (typeof value === "string" && /^[\t\r\n ]*[=+@-]/.test(s)) s = "'" + s;
  return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

export function resultCSV(result: ExportResult): string {
  return [result.columns.map(csvCell).join(","), ...result.rows.map(row => row.map(csvCell).join(","))].join("\r\n");
}


const cellText = (value: unknown) => typeof value === "object" ? JSON.stringify(value) : String(value);

// Tab-separated text pastes into Excel, Numbers and Google Sheets as cells.
// Quoting and formula escaping follow the CSV rules, with tab as separator.
export function resultTSV(result: ExportResult): string {
  const cell = (value: unknown) => {
    if (value === null || value === undefined) return "";
    let text = cellText(value);
    if (typeof value === "string" && /^[\t\r\n ]*[=+@-]/.test(text)) text = "'" + text;
    return /["\t\r\n]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
  };
  return [result.columns.map(cell).join("\t"), ...result.rows.map(row => row.map(cell).join("\t"))].join("\n");
}

// A GitHub-flavored Markdown table for tickets, docs and chat.
export function resultMarkdown(result: ExportResult): string {
  const cell = (value: unknown) => value === null || value === undefined ? "NULL" : cellText(value).replace(/\\/g, "\\\\").replace(/\|/g, "\\|").replace(/\r?\n/g, "<br>");
  return [
    `| ${result.columns.map(cell).join(" | ")} |`,
    `| ${result.columns.map(() => "---").join(" | ")} |`,
    ...result.rows.map(row => `| ${row.map(cell).join(" | ")} |`),
  ].join("\n");
}

// The table INSERTs target: the one table every traced column comes from, or
// a placeholder to rename when the result joins tables or has no origins.
export function insertTarget(result: ExportResult): { schema: string; table: string } | null {
  const origins = result.columnOrigins ?? [];
  const first = origins.find(origin => origin);
  if (!first || origins.length !== result.columns.length || origins.some(origin => !origin || origin.schema !== first.schema || origin.table !== first.table)) return null;
  return { schema: first.schema, table: first.table };
}

// One INSERT per row, literals written for the engine as row edits are.
export function resultInserts(engine: string, result: ExportResult): string {
  const target = insertTarget(result);
  const quote = (name: string) => quoteIdentifier(engine, name);
  const table = target ? [target.schema, target.table].filter(Boolean).map(quote).join(".") : quote("my_table");
  const columns = (target ? result.columnOrigins!.map(origin => origin!.column) : result.columns).map(quote).join(", ");
  return result.rows.map(row => `INSERT INTO ${table} (${columns}) VALUES (${row.map((value, index) => sqlLiteral(engine, value, result.columnTypes?.[index])).join(", ")});`).join("\n");
}
