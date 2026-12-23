// MongoDB and Elasticsearch results arrive as one "document" column. A chart
// needs fields, so their documents are opened into columns: top-level
// fields by name, nested objects as dotted paths ("address.city"), an
// Elasticsearch hit's _source fields under their own names. MongoDB's typed
// values ({"$date": …}, {"$numberDecimal": …}, {"$oid": …}) stay single
// values; the chart reads dates and numbers from them.
import type { ChartInput } from "./chartData.ts";

const MAX_FIELDS = 60;
const MAX_DEPTH = 3;
const SAMPLE = 1000;

function parsed(value: unknown): Record<string, unknown> | null {
  if (typeof value === "string" && value.trimStart().startsWith("{")) {
    try { value = JSON.parse(value); } catch { return null; }
  }
  return value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : null;
}

function isTypedValue(value: Record<string, unknown>): boolean {
  const keys = Object.keys(value);
  return keys.length > 0 && keys.length <= 2 && keys.every(key => key.startsWith("$"));
}

function flatten(document: Record<string, unknown>, into: Map<string, unknown>, prefix = "", depth = 0) {
  for (const [key, value] of Object.entries(document)) {
    if (!prefix && (key === "_aggregations" || key === "_searchAfter")) continue;
    // An Elasticsearch hit's fields live in _source; they chart under their own names.
    const path = !prefix && key === "_source" ? "" : prefix ? `${prefix}.${key}` : key;
    const object = value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : null;
    if (object && !isTypedValue(object) && depth < MAX_DEPTH) flatten(object, into, path, depth + 1);
    else if (path) into.set(path, value);
  }
}

/** The documents as columns, or null when the result isn't one column of documents. */
export function documentRows<T extends ChartInput>(result: T): T | null {
  if (result.columns.length !== 1 || !result.rows.length) return null;
  const documents = result.rows.map(row => parsed(row[0]));
  if (documents.some(document => document === null)) return null;
  const columns: string[] = [];
  const seen = new Set<string>();
  const flat = documents.map((document, index) => {
    const fields = new Map<string, unknown>();
    flatten(document!, fields);
    if (index < SAMPLE) for (const key of fields.keys()) if (!seen.has(key) && columns.length < MAX_FIELDS) { seen.add(key); columns.push(key); }
    return fields;
  });
  if (!columns.length) return null;
  return { ...result, columns, columnTypes: undefined, columnOrigins: undefined, rows: flat.map(fields => columns.map(column => fields.get(column) ?? null)) };
}
