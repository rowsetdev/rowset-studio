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
// KEYS pattern and the plain SCAN 0 MATCH pattern list keys, as the shell
// does: through the key browser's cursor-based scan (KEYS itself would stall
// a large server), as a table of key, type, TTL and value.
export function redisKeyListing(args: string[]): string | null {
  const verb = args[0]?.toUpperCase();
  if (verb === "KEYS" && args.length === 2) return args[1];
  if (verb === "SCAN" && args.length === 4 && args[1] === "0" && args[2].toUpperCase() === "MATCH") return args[3];
  return null;
}

// args is the command that produced result. INFO, CLIENT LIST and SLOWLOG
// GET reply in shapes made for reading in a terminal; they become tables, as
// Redis Insight shows them.
export function redisReplyRows(result: unknown, args: string[] = []): { columns: string[]; rows: unknown[][] } {
  const command = args.slice(0, 2).map(arg => arg.toUpperCase());
  if (command[0] === "INFO" && typeof result === "string") return infoRows(result);
  if (command[0] === "CLIENT" && command[1] === "LIST" && typeof result === "string") return clientRows(result);
  if (command[0] === "SLOWLOG" && command[1] === "GET" && Array.isArray(result)) return slowlogRows(result);
  if (Array.isArray(result) && withScores(args)) return scoredRows(result);
  if (Array.isArray(result)) return { columns: ["#", "value"], rows: result.map((item, position) => [position + 1, item]) };
  if (result && typeof result === "object") return { columns: ["field", "value"], rows: Object.entries(result) };
  return { columns: ["result"], rows: [[result]] };
}

// Sorted-set replies WITHSCORES: one row per member, its score a number.
const SCORED = new Set(["ZRANGE", "ZREVRANGE", "ZRANGEBYSCORE", "ZREVRANGEBYSCORE", "ZPOPMIN", "ZPOPMAX", "ZRANDMEMBER", "ZUNION", "ZINTER", "ZDIFF"]);
function withScores(args: string[]) {
  return SCORED.has((args[0] ?? "").toUpperCase()) && args.some(arg => arg.toUpperCase() === "WITHSCORES");
}

// RESP3 sends [member, score] pairs; RESP2 a flat member, score, member… list.
function scoredRows(result: unknown[]) {
  const pairs = result.every(item => Array.isArray(item) && item.length === 2)
    ? (result as unknown[][])
    : Array.from({ length: Math.floor(result.length / 2) }, (_, index) => [result[index * 2], result[index * 2 + 1]]);
  const score = (value: unknown) => (typeof value === "string" && value.trim() !== "" && Number.isFinite(Number(value)) ? Number(value) : value);
  return { columns: ["#", "member", "score"], rows: pairs.map(([member, value], position) => [position + 1, member, score(value)]) };
}

// "# Server\r\nredis_version:7.4.1\r\n..." as section, field, value.
function infoRows(text: string) {
  const rows: unknown[][] = [];
  let section = "";
  for (const line of text.split(/\r?\n/)) {
    if (line.startsWith("#")) section = line.slice(1).trim();
    else if (line.includes(":")) rows.push([section, line.slice(0, line.indexOf(":")), line.slice(line.indexOf(":") + 1)]);
  }
  return { columns: ["section", "field", "value"], rows };
}

// One "id=7 addr=127.0.0.1:5000 ... cmd=client|list" line per client.
function clientRows(text: string) {
  const clients = text.split(/\r?\n/).filter(Boolean).map(line => Object.fromEntries(line.split(" ").map(pair => [pair.slice(0, pair.indexOf("=")), pair.slice(pair.indexOf("=") + 1)])));
  const columns = [...new Set(clients.flatMap(client => Object.keys(client)))];
  return { columns, rows: clients.map(client => columns.map(column => client[column] ?? null)) };
}

// [id, unix seconds, microseconds, [command, args...], client, client name].
function slowlogRows(entries: unknown[]) {
  const rows = entries.filter(Array.isArray).map(([id, at, micros, command, client, name]) => [
    id,
    typeof at === "number" ? new Date(at * 1000).toISOString() : at,
    micros,
    Array.isArray(command) ? command.join(" ") : command,
    client ?? null,
    name || null,
  ]);
  return { columns: ["id", "started", "duration_us", "command", "client", "client_name"], rows };
}
