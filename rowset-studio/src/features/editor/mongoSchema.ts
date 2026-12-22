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
