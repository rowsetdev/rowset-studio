// Reading a JSON file into a table. What a database hands back is more often
// JSON than CSV - mongoexport, an HTTP API, a previous Rowset export - and
// until now that had to be converted somewhere else first.
//
// Two shapes are read: an array of documents, and one document per line, the
// shape mongoexport writes. The preview only sees the start of the file, so
// it reads whole documents from what it has and leaves the rest to the
// server, which is given the field order the mapping was built from.

export type ImportFormat = "csv" | "json" | "ndjson";

/** A file saved from a spreadsheet or an editor often starts with a byte
 * order mark, which is not part of the first field name or the first brace. */
function withoutBOM(text: string): string {
  return text.charCodeAt(0) === 0xfeff ? text.slice(1) : text;
}

export interface JsonPreview {
  format: "json" | "ndjson";
  /** Field names, in the order the preview found them. */
  fields: string[];
  /** The documents the preview could read, as values in field order. */
  rows: string[][];
}

/** The format a file holds, from its name and the start of its contents. */
export function detectFormat(name: string, sample: string): ImportFormat {
  const lower = name.toLowerCase();
  if (lower.endsWith(".ndjson") || lower.endsWith(".jsonl")) return "ndjson";
  const text = withoutBOM(sample).trimStart();
  if (lower.endsWith(".json")) return text.startsWith("[") ? "json" : "ndjson";
  if (!text.startsWith("[") && !text.startsWith("{")) return "csv";
  // A .txt or extensionless file that begins as JSON is read as JSON.
  return text.startsWith("[") ? "json" : "ndjson";
}

/** The text a JSON value becomes in a column, matching what the server does. */
export function jsonCellText(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  return JSON.stringify(value);
}

function fieldsOf(documents: Record<string, unknown>[]): string[] {
  const fields: string[] = [];
  for (const document of documents) {
    for (const key of Object.keys(document)) if (!fields.includes(key)) fields.push(key);
  }
  return fields;
}

/**
 * Reads up to maxRows documents from the start of a file. The sample is cut
 * at a byte boundary, so the last document in it is usually incomplete:
 * whatever cannot be parsed is dropped rather than shown as an error.
 */
export function jsonPreview(sample: string, format: "json" | "ndjson", maxRows = 50): JsonPreview {
  const text = withoutBOM(sample);
  const documents: Record<string, unknown>[] = [];
  if (format === "ndjson") {
    for (const line of text.split("\n")) {
      if (documents.length >= maxRows) break;
      const trimmed = line.trim();
      if (!trimmed) continue;
      try {
        const value = JSON.parse(trimmed);
        if (value && typeof value === "object" && !Array.isArray(value)) documents.push(value as Record<string, unknown>);
      } catch {
        // The sample ends mid-document; the rest of the file is the
        // server's to read.
        break;
      }
    }
  } else {
    for (const value of readArrayHead(text, maxRows)) documents.push(value);
  }
  const fields = fieldsOf(documents);
  return { format, fields, rows: documents.map((document) => fields.map((field) => jsonCellText(document[field]))) };
}

/**
 * The documents at the start of a JSON array, from a sample that is almost
 * certainly cut off part way through. Scans for the top-level commas that
 * separate elements and parses each piece on its own.
 */
function readArrayHead(text: string, maxRows: number): Record<string, unknown>[] {
  const start = text.indexOf("[");
  if (start < 0) return [];
  const documents: Record<string, unknown>[] = [];
  let depth = 0, inString = false, escaped = false, elementStart = -1;
  for (let index = start + 1; index < text.length && documents.length < maxRows; index++) {
    const character = text[index];
    if (inString) {
      if (escaped) escaped = false;
      else if (character === "\\") escaped = true;
      else if (character === '"') inString = false;
      continue;
    }
    if (character === '"') { inString = true; continue; }
    if (character === "{" || character === "[") { if (depth === 0) elementStart = index; depth++; continue; }
    if (character === "}" || character === "]") {
      depth--;
      if (depth === 0 && elementStart >= 0) {
        try {
          const value = JSON.parse(text.slice(elementStart, index + 1));
          if (value && typeof value === "object" && !Array.isArray(value)) documents.push(value as Record<string, unknown>);
        } catch {
          break;
        }
        elementStart = -1;
      }
      if (depth < 0) break;
    }
  }
  return documents;
}
