// Kibana Dev Tools requests typed in the editor: "GET /orders/_search" on the
// first line, the body (a JSON object, or NDJSON for _bulk and _msearch) on
// the lines after it. A source starting with "{" is the search bar's JSON
// search instead.
export interface ElasticsearchRequest {
  method: string;
  path: string;
  body?: unknown;
  text?: string;
}

const requestLine = /^\s*(GET|HEAD|POST|PUT|DELETE)\s+(\S+)[ \t]*(?:\r?\n|$)/i;

export function parseElasticsearchRequest(source: string): ElasticsearchRequest | null {
  const match = requestLine.exec(source);
  if (!match) return null;
  const request: ElasticsearchRequest = { method: match[1].toUpperCase(), path: match[2] };
  const rest = source.slice(match[0].length).trim();
  if (!rest) return request;
  try { request.body = JSON.parse(rest); }
  catch { request.text = `${rest}\n`; }
  return request;
}

// A search response shows its hits as rows of _id and _source fields; any
// other response is one JSON value, and _cat answers with text.
export function elasticsearchReplyRows(result: unknown, text?: string): { columns: string[]; columnTypes?: string[]; rows: unknown[][] } {
  if (text !== undefined && result === undefined) return { columns: ["result"], rows: [[text]] };
  const hits = (result as { hits?: { hits?: { _id?: string; _source?: Record<string, unknown> }[] } } | null)?.hits?.hits;
  if (Array.isArray(hits) && hits.length > 0) {
    const fields = [...new Set(hits.flatMap(hit => Object.keys(hit._source ?? {})))].sort();
    return { columns: ["_id", ...fields], rows: hits.map(hit => [hit._id, ...fields.map(field => hit._source?.[field] ?? null)]) };
  }
  return { columns: ["result"], columnTypes: ["JSON"], rows: [[result]] };
}
