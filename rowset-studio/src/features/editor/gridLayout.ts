// How wide a result column should be, and how tall its rows are. A grid that
// gives every column the same generous width shows a third of the columns a
// database client shows on the same screen, so widths are measured from what
// the column actually holds and the extra space a comfortable row leaves is
// made optional.

export type GridDensity = "dense" | "compact" | "comfortable";

/** The levels in the order the grid's own control cycles through them. */
export const densityOrder: GridDensity[] = ["dense", "compact", "comfortable"];

export interface DensityMetrics {
  /** Row height in pixels, which the virtualiser also uses to place rows. */
  rowHeight: number;
  /** Tailwind classes for a cell's padding. */
  cellPadding: string;
  /** Tailwind class for the text size of the grid. */
  fontClass: string;
  /** Average character width at that text size, for the column widths. */
  charWidth: number;
  /** What the control calls this level, and what it says it does. */
  label: string;
  title: string;
}

export const densities: Record<GridDensity, DensityMetrics> = {
  // Dense is the default: it matches what a desktop database client fits on
  // the same screen, about a fifth more rows than Compact, at a text size
  // that is still the one those clients use by default.
  dense: { rowHeight: 20, cellPadding: "px-1.5 py-0", fontClass: "text-[11px]", charWidth: 6.0, label: "Dense", title: "Dense rows: the most rows and columns on screen. Click for compact rows." },
  compact: { rowHeight: 24, cellPadding: "px-2 py-0.5", fontClass: "text-xs", charWidth: 6.6, label: "Compact", title: "Compact rows. Click for roomier rows." },
  comfortable: { rowHeight: 32, cellPadding: "px-2 py-1.5", fontClass: "text-xs", charWidth: 6.6, label: "Roomy", title: "Roomier rows. Click for the densest rows." },
};

// Character widths at the grid's text size. The grid is not monospaced, so
// these are the averages that keep a column from cutting its own values off
// without measuring every string in the DOM.
const headerCharWidth = 6.9;
/** The type under the name is set smaller. */
const typeCharWidth = 5.4;
/** A key or foreign-key mark before the name. */
const markWidth = 27;
/** Border and padding; the header adds its resize handle. */
const cellChrome = 18;
const headerChrome = 26;

/** A column never narrows past this, so a one-character name stays readable. */
export const minColumnWidth = 54;
/** Nor past this, so one long value cannot push every other column off-screen. */
export const maxColumnWidth = 320;
/** A result of one column has nothing to push away: a plan, a definition. */
export const maxOnlyColumnWidth = 1000;

/** Width of the row-number gutter for a result of this many rows. */
export function gutterWidth(rows: number, density: GridDensity): number {
  return Math.max(30, String(rows).length * densities[density].charWidth + 16);
}

// A sample decides the width. A result of 10,000 rows would otherwise measure
// 10,000 strings on every render. Half of it is the first rows, the ones seen
// first; the rest is spread over the result, because an ascending number is
// longest at the end.
const sampleRows = 120;

function sampledRows(rows: unknown[][]): unknown[][] {
  if (rows.length <= sampleRows * 2) return rows;
  const step = (rows.length - 1 - sampleRows) / (sampleRows - 1);
  return [...rows.slice(0, sampleRows), ...Array.from({ length: sampleRows }, (_, index) => rows[sampleRows + Math.round(index * step)])];
}

export function measureText(value: unknown): number {
  if (value == null) return 4; // "NULL"
  if (typeof value === "object") return JSON.stringify(value).length;
  return String(value).length;
}

/**
 * The width each column gets when the user has not resized it, measured from
 * the header (name, type and the number of key marks) and a sample of the rows.
 * measure gives the length of a value as the grid shows it.
 */
export function autoColumnWidths(columns: string[], rows: unknown[][], types?: string[], density: GridDensity = "dense", marks: number[] = [], measure: (value: unknown, column: number) => number = measureText): number[] {
  const sample = sampledRows(rows);
  const charWidth = densities[density].charWidth;
  const widest = columns.length === 1 ? maxOnlyColumnWidth : maxColumnWidth;
  return columns.map((name, index) => {
    let longest = 0;
    for (const row of sample) {
      const length = measure(row?.[index], index);
      if (length > longest) longest = length;
      // Nothing is gained by measuring further once a column is already at
      // its widest.
      if (longest * charWidth + cellChrome >= widest) break;
    }
    const header = Math.max(
      name.length * headerCharWidth + headerChrome + (marks[index] ?? 0) * markWidth,
      (types?.[index]?.length ?? 0) * typeCharWidth + cellChrome,
    );
    const content = longest * charWidth + cellChrome;
    return Math.round(Math.min(widest, Math.max(minColumnWidth, header, content)));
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
