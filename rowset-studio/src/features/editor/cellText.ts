// How a result value reads as text.

/** A value as text: documents as JSON, NULL as nothing. */
export function cellText(value: unknown): string {
  return value == null ? "" : typeof value === "object" ? JSON.stringify(value) : String(value);
}

// A cell shows one line, a few hundred characters at most. Laying out all of a
// long value is what makes scrolling past documents and shapes stall.
const cellCharacters = 300;

/** The start of a long value, for a grid cell. Copying, exporting and inspecting use the value itself. */
export function cellPreview(value: unknown): string {
  const text = cellText(value);
  return text.length > cellCharacters ? `${text.slice(0, cellCharacters)}…` : text;
}

// Core ends a value too large to send with a line that says how much of it is
// here (json_values.go). Such a value must never be written back.
const shortenedNote = /\n\.\.\. [^\n]* Export the table, or select a part of this value, to read all of it\.$/;

/** Whether only the start of this value was sent. */
export function isShortened(value: unknown): boolean {
  return typeof value === "string" && value.endsWith("to read all of it.") && shortenedNote.test(value);
}
