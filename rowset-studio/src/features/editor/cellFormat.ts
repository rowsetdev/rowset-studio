import { numericType } from "./resultSort.ts";
import { cellPreview, cellText } from "./cellText.ts";

// How a result value is shown in the grid. Only the display changes: copying,
// exporting, filtering and editing use the value the database returned.

/** Nullable(Int64) and LowCardinality(String) hold what is inside them. */
function plainType(type = ""): string {
  const wrapped = /^(?:nullable|lowcardinality)\((.*)\)$/i.exec(type.trim());
  return wrapped ? plainType(wrapped[1]) : type.trim().replace(/^unsigned\s+/i, "");
}

export function isNumberColumn(type: string | undefined): boolean {
  return numericType.test(plainType(type));
}

/** Numbers line up on the right, so their digits can be compared. */
export function isRightAligned(type: string | undefined, value: unknown): boolean {
  return typeof value === "number" || value != null && isNumberColumn(type);
}

/**
 * The digits of a number before its decimal point in groups of three, or null
 * when there is nothing to group. Four digits stay together, as is usual, which
 * also keeps years readable. Works on the text, so no digit is ever rounded.
 */
export function digitGroups(value: unknown): { sign: string; groups: string[]; rest: string } | null {
  if (typeof value !== "number" && typeof value !== "string") return null;
  const match = /^([+-]?)(\d{5,})(\.\d+)?$/.exec(String(value));
  if (!match) return null;
  const [, sign, digits, rest = ""] = match;
  const first = digits.length % 3 || 3;
  return { sign, groups: [digits.slice(0, first), ...(digits.slice(first).match(/\d{3}/g) ?? [])], rest };
}

const dateType = /date|timestamp/i;
const dateValue = /^(\d{4}-\d{2}-\d{2})(?:[T ](\d{2}:\d{2}:\d{2})(\.\d+)?\s*(Z|[+-]\d{2}(?::?\d{2})?)?)?$/;

interface DateParts { date: string; time?: string; fraction: string; zone?: string }

function dateParts(value: unknown, type: string | undefined): DateParts | null {
  if (typeof value !== "string" || !dateType.test(type ?? "")) return null;
  const match = dateValue.exec(value);
  if (!match) return null; // infinity, a year before 1000, SQL Server's rowversion
  const [, date, time, fraction = "", zone] = match;
  const digits = zone?.replace(/\D/g, "").padEnd(4, "0");
  return { date, time, fraction, zone: zone && (zone === "Z" ? "+00:00" : `${zone[0]}${digits!.slice(0, 2)}:${digits!.slice(2)}`) };
}

/** A date in one form whatever the engine sent: 2026-12-25 10:00:00+03:00. The time is never moved to another zone. */
export function dateText(value: unknown, type: string | undefined): string | null {
  const parts = dateParts(value, type);
  return parts && (parts.time ? `${parts.date} ${parts.time}${parts.fraction}${parts.zone ?? ""}` : parts.date);
}

const relative = new Intl.RelativeTimeFormat("en", { numeric: "auto" });
const longDate = new Intl.DateTimeFormat("en-GB", { weekday: "long", day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });
const localTime = new Intl.DateTimeFormat("en-GB", { dateStyle: "medium", timeStyle: "medium" });
const steps: [Intl.RelativeTimeFormatUnit, number][] = [["year", 31_557_600], ["month", 2_629_800], ["day", 86_400], ["hour", 3600], ["minute", 60]];

export function timeAgo(milliseconds: number): string {
  const seconds = milliseconds / 1000;
  const [unit, size] = steps.find(([, size]) => Math.abs(seconds) >= size) ?? ["second", 1];
  return relative.format(Math.trunc(seconds / size), unit);
}

/** What hovering a date says: its time zone, the same moment here, and how long ago it was. */
export function dateHint(value: unknown, type: string | undefined, now = Date.now()): string | null {
  const parts = dateParts(value, type);
  if (!parts) return null;
  const { date, time, fraction, zone } = parts;
  if (!time) {
    const day = Date.parse(`${date}T00:00:00Z`);
    if (Number.isNaN(day)) return null;
    const here = new Date(now);
    const days = Math.round((day - Date.UTC(here.getFullYear(), here.getMonth(), here.getDate())) / 86_400_000);
    return `${longDate.format(day)} · ${Math.abs(days) < 31 ? relative.format(days, "day") : timeAgo(days * 86_400_000)}`;
  }
  const moment = Date.parse(`${date}T${time}${fraction.slice(0, 4)}${zone ?? ""}`);
  if (Number.isNaN(moment)) return null;
  return zone
    ? `Time zone UTC${zone} · ${localTime.format(moment)} on this computer · ${timeAgo(moment - now)}`
    : `No time zone stored · ${timeAgo(moment - now)} if this is local time`;
}

/** Whether a value is a document: an object the engine sent, or text in a JSON column. */
export function isDocument(value: unknown, type?: string): boolean {
  if (typeof value === "object") return value !== null;
  return typeof value === "string" && /^jsonb?$/i.test(plainType(type)) && /^\s*[[{]/.test(value);
}

/** A document on one line. Long ones are cut before their line breaks are looked for. */
export function documentPreview(value: unknown): string {
  return cellPreview(typeof value === "string" ? value.slice(0, 2000).replace(/\s*\n\s*/g, " ") : value);
}

/** What a cell shows for a value, as text; the grid measures its columns with it. */
export function shownText(value: unknown, type?: string): string {
  if (value == null) return "NULL";
  if (value === "") return "empty";
  if (typeof value === "boolean") return "✓";
  return dateText(value, type) ?? cellText(value);
}

/** A number JavaScript would round, kept as it is written in the document. */
export class ExactNumber {
  readonly text: string;
  constructor(text: string) { this.text = text; }
}

type SourceReviver = (key: string, item: unknown, context?: { source?: string }) => unknown;
const parseWithSource = JSON.parse as (text: string, reviver: SourceReviver) => unknown;
/** Whether this browser hands the reviver the text of a number. */
const readsSource = parseWithSource("1", (_, item, context) => context?.source === "1" ? true : item) === true;

/** The document in a value, for the tree view, or undefined when it holds none. */
export function parseDocument(value: unknown): object | undefined {
  if (value !== null && typeof value === "object") return value;
  if (typeof value !== "string" || !/^\s*[[{]/.test(value)) return undefined;
  // Without the source text a long number would be shown rounded, so such a
  // document is only shown as its text.
  if (!readsSource && /\d{16,}/.test(value)) return undefined;
  try {
    const parsed = parseWithSource(value, (_, item, context) => typeof item === "number" && context?.source && context.source.length > 15 && String(item) !== context.source ? new ExactNumber(context.source) : item);
    return parsed !== null && typeof parsed === "object" ? parsed : undefined;
  } catch {
    return undefined;
  }
}
