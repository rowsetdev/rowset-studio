import { digitGroups, documentPreview, isDocument, shownText } from "./cellFormat.ts";
import { cellPreview } from "./cellText.ts";

// How wide a result column should be, and how tall its rows are. A grid that
// gives every column the same generous width shows a third of the columns a
// database client shows on the same screen, so widths are measured from what
// the column actually holds and the extra space a comfortable row leaves is
// made optional.

export type GridDensity = "compact" | "default" | "roomy";

/** The levels as the View settings list them. */
export const densityOrder: GridDensity[] = ["compact", "default", "roomy"];

export interface DensityMetrics {
  /** Row height in pixels, which the virtualiser also uses to place rows. */
  rowHeight: number;
  /** Tailwind classes for a cell's padding. */
  cellPadding: string;
  /** Tailwind class for the text size of the grid. */
  fontClass: string;
  /** That text size in pixels, for measuring. */
  fontSize: number;
  /** The left and right padding in cellPadding together, in pixels. */
  padding: number;
  /** What the View settings call this level. */
  label: string;
}

export const densities: Record<GridDensity, DensityMetrics> = {
  // Compact fits what a desktop database client fits on the same screen.
  compact: { rowHeight: 20, cellPadding: "px-1.5 py-0", fontClass: "text-[11px]", fontSize: 11, padding: 12, label: "Compact" },
  default: { rowHeight: 24, cellPadding: "px-2 py-0.5", fontClass: "text-xs", fontSize: 12, padding: 16, label: "Default" },
  roomy: { rowHeight: 32, cellPadding: "px-2 py-1.5", fontClass: "text-xs", fontSize: 12, padding: 16, label: "Roomy" },
};

/** The type after the name is set smaller. */
export const typeFontSize = 9.5;
/** The space between the parts of a header, and the room its sort arrow needs. */
const headerGap = 6;
const sortIconWidth = 11;
/** A key or foreign-key mark before the name, with the gap after it. */
const markWidth = 27;
/** The line between columns, and room for what rounding takes. */
const cellBorder = 1;
const safety = 4;
/** Padding and border of the NULL and empty marks. */
const badgeChrome = 10;

/** The width of a piece of text in pixels. */
export type TextMeasure = (text: string, fontSize: number, weight?: number) => number;

const fonts = new Map<string, (character: string) => number>();

function characterWidths(fontSize: number, weight: number): (character: string) => number {
  const key = `${weight} ${fontSize}`;
  const known = fonts.get(key);
  if (known) return known;
  const canvas = typeof document === "undefined" ? null : document.createElement("canvas").getContext("2d");
  // Without a canvas the estimate is on the wide side.
  let width = (_: string) => fontSize * 0.65;
  if (canvas) {
    canvas.font = `${weight} ${fontSize}px ${getComputedStyle(document.body).fontFamily}`;
    // Numbers are set with digits of one width, that of the widest.
    const digit = Math.max(...[..."0123456789"].map(character => canvas.measureText(character).width));
    const widths = new Map<string, number>([..."0123456789"].map(character => [character, digit]));
    width = character => {
      let known = widths.get(character);
      if (known === undefined) widths.set(character, known = canvas.measureText(character).width);
      return known;
    };
  }
  fonts.set(key, width);
  return width;
}

/**
 * Measures text in the font the grid is drawn with. An average per character
 * cut off a value of wide ones. Adding up the characters, each measured once,
 * is fast enough for every value of a result.
 */
export const measureText: TextMeasure = (text, fontSize, weight = 400) => {
  const width = characterWidths(fontSize, weight);
  let total = 0;
  for (const character of text) total += width(character);
  return total;
};

/** A column never narrows past this, so a one-character name stays readable. */
export const minColumnWidth = 54;
/** Nor past this, so one long value cannot push every other column off-screen. */
export const maxColumnWidth = 320;
/**
 * A result of one column has nothing to push away: a plan, a definition. A
 * header may take this much too, since its name is never cut to fit the data.
 */
export const maxOnlyColumnWidth = 1000;

/** Width of the row-number gutter for a result of this many rows. */
export function gutterWidth(rows: number, density: GridDensity): number {
  return Math.max(30, measureText(String(rows), densities[density].fontSize) + densities[density].padding + cellBorder + safety);
}

/** The room a value needs in its cell, measured as the grid shows it. */
export function cellWidth(value: unknown, type: string | undefined, density: GridDensity, grouped = false, measure: TextMeasure = measureText): number {
  const { fontSize, padding } = densities[density];
  const chrome = padding + cellBorder + safety;
  if (value == null || value === "") return measure(shownText(value), fontSize) + badgeChrome + chrome;
  const gaps = grouped ? (digitGroups(value)?.groups.length ?? 1) - 1 : 0;
  const text = isDocument(value, type) ? documentPreview(value) : cellPreview(shownText(value, type));
  return measure(text, fontSize) + gaps * 0.28 * fontSize + chrome;
}

// Every row is measured up to this many at once. Of a longer result this many
// rows are, spread over all of it, and the rest as they come into view.
const measuredRows = 20_000;

/**
 * The widest cell of each column. Rows from `from` on are added to what
 * `widest` already holds, so a result that streams in is measured once.
 * A column that reached maxOnlyColumnWidth needs no more measuring.
 */
export function widestCells(rows: unknown[][], widest: number[], width: (value: unknown, column: number) => number, from = 0): number[] {
  const step = Math.max(1, (rows.length - from) / measuredRows);
  for (let position = from; position < rows.length; position += step) {
    const row = rows[Math.floor(position)];
    for (let column = 0; column < widest.length; column++) {
      if (widest[column] < maxOnlyColumnWidth) widest[column] = Math.max(widest[column], width(row?.[column], column));
    }
  }
  return widest;
}

/**
 * The width each column gets when the user has not resized it: that of its
 * whole header (name, type and the number of key marks) or of its widest cell,
 * whichever is more. Only long values are capped.
 */
export function autoColumnWidths(columns: string[], widest: number[], types: string[] = [], density: GridDensity = "default", marks: number[] = [], measure: TextMeasure = measureText): number[] {
  const { fontSize, padding } = densities[density];
  const cap = columns.length === 1 ? maxOnlyColumnWidth : maxColumnWidth;
  return columns.map((name, index) => {
    const type = types[index];
    const header = padding + cellBorder + safety + (marks[index] ?? 0) * markWidth + measure(name, fontSize, 500)
      + (type ? headerGap + measure(type, typeFontSize) : 0) + headerGap + sortIconWidth;
    return Math.ceil(Math.max(minColumnWidth, Math.min(maxOnlyColumnWidth, header), Math.min(cap, widest[index] ?? 0)));
  });
}

/** True when a column holds XML, which is shown as a link to its own view. */
export function isXmlColumn(type: string | undefined, sample: unknown): boolean {
  if (type && type.toUpperCase().includes("XML")) return true;
  // A document, a processing instruction (SQL Server returns a plan or a
  // statement as "<?query ... ?>") or a declaration all open the same way.
  return typeof sample === "string" && /^\s*<[?!]?[A-Za-z_]/.test(sample) && sample.includes(">");
}

/**
 * Lays an XML document out one element per line, the way a database client's
 * XML viewer does. The text is never changed, only the whitespace between
 * tags, so what is shown is still what is stored.
 */
export function formatXml(xml: string): string {
  const text = xml.trim();
  if (!text) return text;
  // Split on tag boundaries, keeping the tags and the text between them.
  const parts = text.replace(/>\s+</g, "><").split(/(<[^>]*>)/).filter(part => part !== "");
  const lines: string[] = [];
  let depth = 0;
  for (const part of parts) {
    if (!part.startsWith("<")) {
      if (part.trim()) lines.push("  ".repeat(depth) + part.trim());
      continue;
    }
    const closing = part.startsWith("</");
    // <?xml ?>, <!-- -->, <!DOCTYPE> and <self-closing/> open nothing.
    const standalone = part.startsWith("<?") || part.startsWith("<!") || part.endsWith("/>");
    if (closing) depth = Math.max(0, depth - 1);
    lines.push("  ".repeat(depth) + part);
    if (!closing && !standalone) depth++;
  }
  return lines.join("\n");
}

// A browser will not make an element taller than about 2^24 pixels. At the
// height of a dense row that is a ceiling of roughly 838,000 rows: past it
// the grid's spacer stopped growing, so the rows below it could not be
// scrolled to at all, while the status bar went on counting them. Above the
// cap the scrollbar stands in for the result rather than matching it pixel
// for pixel - a pixel of travel moves a little more than a row - and the
// rendered rows are placed where that travel says they belong.
export const maxScrollHeight = 16_000_000;

export interface GridWindow {
  /** Index of the first row to render. */
  start: number;
  /** One past the index of the last row to render. */
  end: number;
  /** Height of the spacer above the rendered rows, in pixels. */
  paddingTop: number;
  /** Height of the spacer below them, in pixels. */
  paddingBottom: number;
  /** Whether the scrollbar is standing in for a taller result. */
  scaled: boolean;
}

/** The rows to render for a scroll position, and the spacers around them. */
export function gridWindow(
  totalRows: number,
  rowHeight: number,
  viewportHeight: number,
  scrollTop: number,
  overscan: number,
): GridWindow {
  const contentHeight = totalRows * rowHeight;
  const scrollHeight = Math.min(contentHeight, maxScrollHeight);
  const scaled = contentHeight > maxScrollHeight;
  const maxScrollTop = Math.max(0, scrollHeight - viewportHeight);
  const clamped = Math.max(0, Math.min(scrollTop, maxScrollTop));
  // Where the result is really read from, which is the same as the scroll
  // position until the result outgrows what the browser will draw.
  const offset = scaled && maxScrollTop > 0
    ? (clamped / maxScrollTop) * Math.max(0, contentHeight - viewportHeight)
    : clamped;
  const start = Math.max(0, Math.floor(offset / rowHeight) - overscan);
  const visibleCount = Math.max(1, Math.ceil(viewportHeight / rowHeight) + overscan * 2);
  const end = Math.min(totalRows, start + visibleCount);
  const paddingTop = Math.max(0, Math.round(start * rowHeight - (offset - clamped)));
  const paddingBottom = Math.max(0, Math.round(scrollHeight - paddingTop - (end - start) * rowHeight));
  return { start, end, paddingTop, paddingBottom, scaled };
}
