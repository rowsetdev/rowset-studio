import type { ColumnInfo, QueryResult, SchemaInfo } from "./api";

// What the schema says about each result column: its declared type, whether it
// is part of the primary key and the column its foreign key points at. This
// only describes a result; editing rows still needs the origins the database
// itself reported.

export interface ColumnReference { schema: string; table: string; column: string }

export interface ResultColumn {
  type: string;
  primaryKey: boolean;
  references?: ColumnReference;
}

const same = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

function findTable(schema: SchemaInfo | undefined, schemaName: string, table: string) {
  const nodes = schema?.schemas ?? [];
  const node = nodes.find(item => same(item.name, schemaName)) ?? (nodes.length === 1 ? nodes[0] : undefined);
  const found = [...(node?.tables ?? []), ...(node?.views ?? [])].find(item => same(item.name, table));
  return node && found ? { schema: node.name, table: found } : undefined;
}

/** Reads "schema.table.column". Names may hold dots, so the schema decides where they end. */
export function parseReference(reference: string, schema?: SchemaInfo): ColumnReference | undefined {
  for (const node of schema?.schemas ?? []) {
    if (!reference.startsWith(`${node.name}.`)) continue;
    for (const table of node.tables ?? []) {
      const prefix = `${node.name}.${table.name}.`;
      const column = reference.startsWith(prefix) && table.columns.find(item => item.name === reference.slice(prefix.length));
      if (column) return { schema: node.name, table: table.name, column: column.name };
    }
  }
  const parts = reference.split(".");
  return parts.length === 3 ? { schema: parts[0], table: parts[1], column: parts[2] } : undefined;
}

const identifier = String.raw`(?:"[^"]+"|\[[^\]]+\]|` + "`[^`]+`" + String.raw`|[A-Za-z_][\w$]*)`;
const starStatement = new RegExp(String.raw`^\s*select\s+(?:top\s*\(?\s*\d+\s*\)?\s+)?\*\s+from\s+(${identifier}(?:\s*\.\s*${identifier}){0,2})\s*(?:;?\s*$|(?:where|order\s+by|limit|offset|fetch)\b)`, "i");

/**
 * The columns of the one table a plain SELECT * reads, for engines that do not
 * report where a result column comes from (SQLite, DuckDB). Anything the text
 * leaves open - a join, an alias, a set operation, other columns - is not
 * guessed at.
 */
export function starColumns(sql: string | undefined, columns: string[], schema: SchemaInfo | undefined): ColumnInfo[] | undefined {
  const match = sql && !/\b(union|intersect|except)\b/i.test(sql) ? starStatement.exec(sql) : null;
  if (!match) return undefined;
  const names = (match[1].match(new RegExp(identifier, "g")) ?? []).map(name => name.replace(/^["[`]|["\]`]$/g, ""));
  const table = names[names.length - 1];
  const owners = (schema?.schemas ?? []).filter(node => (names.length < 2 || same(node.name, names[names.length - 2])) && node.tables?.some(item => same(item.name, table)));
  if (owners.length !== 1) return undefined;
  const found = owners[0].tables.find(item => same(item.name, table))!;
  return found.columns.length === columns.length && found.columns.every((column, index) => column.name === columns[index]) ? found.columns : undefined;
}

export function resultColumns(result: Pick<QueryResult, "columns" | "columnTypes" | "columnOrigins">, schema?: SchemaInfo, sql?: string): ResultColumn[] {
  const star = result.columnOrigins?.some(Boolean) ? undefined : starColumns(sql, result.columns, schema);
  return result.columns.map((_, index) => {
    const origin = result.columnOrigins?.[index];
    const info = origin
      ? findTable(schema, origin.schema, origin.table)?.table.columns.find(column => same(column.name, origin.column))
      : star?.[index];
    return {
      type: info?.dataType || (result.columnTypes?.[index] ?? "").toLowerCase(),
      primaryKey: Boolean(info?.pk),
      references: info?.references ? parseReference(info.references, schema) : undefined,
    };
  });
}
