// Comparing the rows of two tables, the companion to the schema comparison
// that is already here: that one answers "is the structure the same", this
// one answers "is the data the same". Both are the questions asked when a
// change is about to be moved from one environment to another, and the
// second is the one Rowset could not answer.
//
// Rows are matched on a key, not on position: the two tables rarely hold
// their rows in the same order, and a row that moved is not a change.

import { quoteIdentifier, sqlLiteral } from "./rowEdits.ts";

export type RowStatus = "add" | "change" | "remove";

export interface RowDifference {
  /** The key values that identify the row, as text, for display and lookup. */
  id: string;
  status: RowStatus;
  /** The key, column by column, as the source or target reported it. */
  key: unknown[];
  /** The whole row from each side; absent on the side that does not have it. */
  source?: unknown[];
  target?: unknown[];
  /** Indexes of the columns whose values differ. Empty unless "change". */
  columns: number[];
}

export interface TableRows {
  columns: string[];
  rows: unknown[][];
}

/** How a value is compared and shown. Two rows match when every cell matches. */
export function cellText(value: unknown): string {
  if (value === null || value === undefined) return "\u0000NULL";
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

function rowKey(row: unknown[], key: number[]): string {
  return key.map((index) => cellText(row[index])).join("\u0001");
}

/**
 * Differences between two results read from the same columns, matched on the
 * column indexes in key. A key value that appears more than once on a side is
 * reported: without a unique key there is no way to say which row of one side
 * answers which row of the other, and guessing would invent changes.
 */
export function compareRows(source: TableRows, target: TableRows, key: number[]): { differences: RowDifference[]; duplicateKeys: number } {
  const differences: RowDifference[] = [];
  const left = new Map<string, unknown[]>();
  const right = new Map<string, unknown[]>();
  let duplicateKeys = 0;
  for (const [rows, into] of [[source.rows, left], [target.rows, right]] as const) {
    for (const row of rows) {
      const id = rowKey(row, key);
      if (into.has(id)) duplicateKeys++;
      else into.set(id, row);
    }
  }
  const width = Math.max(source.columns.length, target.columns.length);
  for (const id of [...new Set([...left.keys(), ...right.keys()])].sort()) {
    const a = left.get(id), b = right.get(id);
    const keyValues = (a ?? b ?? []).filter((_, index) => key.includes(index));
    if (!a || !b) {
      differences.push({ id, status: a ? "add" : "remove", key: keyValues, source: a, target: b, columns: [] });
      continue;
    }
    const columns: number[] = [];
    for (let index = 0; index < width; index++) {
      if (key.includes(index)) continue;
      if (cellText(a[index]) !== cellText(b[index])) columns.push(index);
    }
    if (columns.length) differences.push({ id, status: "change", key: keyValues, source: a, target: b, columns });
  }
  return { differences, duplicateKeys };
}

/** The statement a result's columns are read with, in a stable order. */
export function readStatement(engine: string, schema: string, table: string, columns: string[], key: number[], limit: number): string {
  const q = (name: string) => quoteIdentifier(engine, name);
  const name = (schema && schema !== "default" ? q(schema) + "." : "") + q(table);
  const order = key.length ? ` ORDER BY ${key.map((index) => q(columns[index]!)).join(", ")}` : "";
  if (engine === "mssql" || engine === "sqlserver") return `SELECT TOP (${limit}) ${columns.map(q).join(", ")} FROM ${name}${order}`;
  return `SELECT ${columns.map(q).join(", ")} FROM ${name}${order} LIMIT ${limit}`;
}

/**
 * Statements that make the target hold what the source holds. Written in the
 * order a person would run them: rows that are missing, then rows that
 * differ, then rows the source no longer has - each one keyed, never
 * positional, so running them twice changes nothing more.
 *
 * The deletes come last and are left commented out. A row the target has and
 * the source does not is as often a row the source has not received yet as it
 * is a row that should go, and a DELETE is the one statement here that cannot
 * be taken back.
 */
export function syncDraft(engine: string, schema: string, table: string, columns: string[], key: number[], differences: RowDifference[], types: (string | undefined)[] = []): string {
  const q = (name: string) => quoteIdentifier(engine, name);
  const name = (schema && schema !== "default" ? q(schema) + "." : "") + q(table);
  const literal = (value: unknown, index: number) => sqlLiteral(engine, value, types[index]);
  const where = (row: unknown[]) => key.map((index) => {
    const value = row[index];
    return value === null || value === undefined ? `${q(columns[index]!)} IS NULL` : `${q(columns[index]!)} = ${literal(value, index)}`;
  }).join(" AND ");

  const lines = [
    "-- Data sync draft: make the target hold what the source holds.",
    `-- Matched on ${key.map((index) => columns[index]).join(", ") || "no key"}. Review before running.`,
  ];
  const added = differences.filter((d) => d.status === "add");
  const changed = differences.filter((d) => d.status === "change");
  const removed = differences.filter((d) => d.status === "remove");

  if (added.length) {
    lines.push("", `-- ${added.length} row(s) the target does not have`);
    for (const d of added) lines.push(`INSERT INTO ${name} (${columns.map(q).join(", ")}) VALUES (${columns.map((_, index) => literal(d.source![index], index)).join(", ")});`);
  }
  if (changed.length) {
    lines.push("", `-- ${changed.length} row(s) that differ`);
    for (const d of changed) lines.push(`UPDATE ${name} SET ${d.columns.map((index) => `${q(columns[index]!)} = ${literal(d.source![index], index)}`).join(", ")} WHERE ${where(d.source!)};`);
  }
  if (removed.length) {
    lines.push("", `-- ${removed.length} row(s) the source does not have. Left commented out:`, "-- a row missing from the source is as often one it has not received", "-- yet as one that should go, and this is the statement that cannot be", "-- taken back.");
    for (const d of removed) lines.push(`-- DELETE FROM ${name} WHERE ${where(d.target!)};`);
  }
  if (!added.length && !changed.length && !removed.length) lines.push("", "-- The compared rows are the same.");
  return lines.join("\n") + "\n";
}
