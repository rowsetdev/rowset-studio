import type { SchemaInfo, TableInfo } from "./api";

// Search is forgiving; object identity and generated SQL keep original names.
export function foldSchemaSearch(value: string): string {
  return value.normalize("NFKD").replace(/\p{M}/gu, "").toLowerCase().replaceAll("ı", "i");
}

export function tableMatchesSearch(schema: string, table: TableInfo, search: string): boolean {
  const needle = foldSchemaSearch(search.trim());
  const matches = (value: string) => foldSchemaSearch(value).includes(needle);
  return !needle || matches(`${schema}.${table.name}`) || (table.columns ?? []).some(column => matches(column.name)) ||
    (table.indexes ?? []).some(index => matches(index.name) || (index.columns ?? []).some(matches) || (index.includedColumns ?? []).some(matches));
}

export function schemaMatchesSearch(schema: SchemaInfo | undefined, search: string): boolean {
  if (!schema || !search.trim()) return false;
  const needle = foldSchemaSearch(search.trim());
  const matches = (value: string) => foldSchemaSearch(value).includes(needle);
  return (schema.schemas ?? []).some(owner =>
    [...(owner.tables ?? []), ...(owner.views ?? [])].some(table => tableMatchesSearch(owner.name, table, needle)) ||
    [...(owner.routines ?? []), ...(owner.triggers ?? []), ...(owner.sequences ?? []), ...(owner.objects ?? [])].some(object => matches(`${owner.name}.${object.name}`)));
}
