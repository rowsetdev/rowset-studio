// Compass-style schema summary for a MongoDB collection: Core samples
// documents with $sample and reports each field path with its types.
export interface MongoFieldSummary { path: string; count: number; types: { type: string; count: number }[] }
export interface MongoSchemaAnalysis { sampled: number; fields: MongoFieldSummary[]; truncated: boolean }

const percent = (count: number, total: number) => {
  if (!total) return "0%";
  const value = (count / total) * 100;
  return value > 0 && value < 1 ? "<1%" : `${Math.round(value)}%`;
};

// "String 98% · Null 2%": each type's share of the documents holding the field.
export function fieldTypes(field: MongoFieldSummary): string {
  if (field.types.length === 1) return field.types[0].type;
  return field.types.map(item => `${item.type} ${percent(item.count, field.count)}`).join(" · ");
}

// Share of sampled documents that hold the field at all.
export function fieldPresence(field: MongoFieldSummary, sampled: number): string {
  return percent(field.count, sampled);
}

export interface MongoIndexStat {
  ops: number;
  since?: string;
  size?: number;
}

// One line under an index, as Compass's Indexes tab shows it: how often it
// was used since the server or the index started, and its size on disk.
// "Never used" since a restart is the hint that an index may be dead weight.
export function indexUsage(stat: MongoIndexStat | undefined): string {
  if (!stat) return "";
  const since = stat.since ? ` since ${new Date(stat.since).toLocaleDateString("en-GB", { day: "numeric", month: "short", year: "numeric", timeZone: "UTC" })}` : "";
  const usage = stat.ops === 0 ? `Never used${since}` : `Used ${stat.ops.toLocaleString("en-US")} ${stat.ops === 1 ? "time" : "times"}${since}`;
  return stat.size === undefined ? usage : `${usage} · ${indexSize(stat.size)}`;
}

function indexSize(bytes: number) {
  if (bytes < 1024 * 1024) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
  if (bytes < 1024 ** 3) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  return `${(bytes / 1024 ** 3).toFixed(2)} GB`;
}
