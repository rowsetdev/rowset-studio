// Redis commands typed in the editor, the way redis-cli reads them: words
// separated by spaces, with "double" or 'single' quotes around a word that
// holds spaces. A source starting with "{" is the key browser's JSON scan
// instead.
export function isRedisCommand(source: string): boolean {
  return !source.trim().startsWith("{");
}

export function redisCommandArgs(source: string): string[] {
  const args: string[] = [];
  const text = source.trim().replace(/;$/, "");
  let index = 0;
  while (index < text.length) {
    while (index < text.length && /\s/.test(text[index])) index++;
    if (index >= text.length) break;
    const quote = text[index];
    if (quote === '"' || quote === "'") {
      let value = "";
      index++;
      while (index < text.length && text[index] !== quote) {
        if (text[index] === "\\" && quote === '"' && index + 1 < text.length) {
          const next = text[++index];
          value += next === "n" ? "\n" : next === "t" ? "\t" : next;
        } else value += text[index];
        index++;
      }
      if (index >= text.length) throw new Error("Close the quoted word.");
      index++;
      if (index < text.length && !/\s/.test(text[index])) throw new Error("Put a space after a quoted word.");
      args.push(value);
      continue;
    }
    const start = index;
    while (index < text.length && !/\s/.test(text[index])) index++;
    args.push(text.slice(start, index));
  }
  if (!args.length) throw new Error("Enter a Redis command, e.g. HGETALL user:1.");
  return args;
}

// A reply that is a list shows one item per row, a hash (HGETALL, CONFIG-
// style maps) one field per row; anything else is one value.
export function redisReplyRows(result: unknown): { columns: string[]; rows: unknown[][] } {
  if (Array.isArray(result)) return { columns: ["#", "value"], rows: result.map((item, position) => [position + 1, item]) };
  if (result && typeof result === "object") return { columns: ["field", "value"], rows: Object.entries(result) };
  return { columns: ["result"], rows: [[result]] };
}
