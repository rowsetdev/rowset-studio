// Remembers each query's chart, so running it again draws the same chart.
// Kept in this browser only, keyed by the connection's engine and the
// statement text; the oldest entries go first once there are too many.
import type { ChartConfig } from "./chartData.ts";

const KEY = "rowset.charts";
const LIMIT = 200;

export interface StoredChart {
  config: ChartConfig;
  source: "loaded" | "database";
  layout: "chart" | "split";
  at: number;
}

/** A short stable key for a statement: whitespace and a trailing semicolon don't change it. */
export function chartKey(scope: string, sql: string): string {
  const text = `${scope}\u0000${sql.replace(/\s+/g, " ").replace(/;\s*$/, "").trim()}`;
  let a = 0x811c9dc5, b = 0x01000193;
  for (let i = 0; i < text.length; i++) {
    a = Math.imul(a ^ text.charCodeAt(i), 16777619);
    b = Math.imul(b + text.charCodeAt(i), 2246822519);
  }
  return (a >>> 0).toString(36) + (b >>> 0).toString(36);
}

function readAll(storage: Storage): Record<string, StoredChart> {
  try { return JSON.parse(storage.getItem(KEY) ?? "{}") ?? {}; } catch { return {}; }
}

export function loadChart(key: string, storage: Storage = localStorage): StoredChart | null {
  return readAll(storage)[key] ?? null;
}

export function saveChart(key: string, chart: Omit<StoredChart, "at">, storage: Storage = localStorage, now = Date.now()) {
  const all = readAll(storage);
  all[key] = { ...chart, at: now };
  const keys = Object.keys(all);
  if (keys.length > LIMIT) keys.sort((a, b) => all[a].at - all[b].at).slice(0, keys.length - LIMIT).forEach(old => delete all[old]);
  try { storage.setItem(KEY, JSON.stringify(all)); } catch { /* storage full: the chart just isn't remembered */ }
}

export function forgetChart(key: string, storage: Storage = localStorage) {
  const all = readAll(storage);
  delete all[key];
  storage.setItem(KEY, JSON.stringify(all));
}
