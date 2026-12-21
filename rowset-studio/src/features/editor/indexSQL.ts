import { quoteIdentifier } from "./rowEdits.ts";

export function supportsIndexSQL(engine: string): boolean {
  return ["postgres", "postgresql", "mysql", "mariadb", "mssql", "sqlserver", "sqlite", "duckdb", "cockroachdb"].includes(engine);
}

export function createIndexSQL(engine: string, schema: string, table: string, name: string, columns: { name: string; direction: "ASC" | "DESC" }[], unique: boolean): string {
  if (!supportsIndexSQL(engine)) throw new Error("Index scripts are unavailable for this engine.");
  if (!name.trim() || name.includes("\0")) throw new Error("Enter an index name.");
  if (!columns.length) throw new Error("Select at least one column.");
  if (new Set(columns.map(c => c.name)).size !== columns.length) throw new Error("Select each column once.");
  if (columns.some(c => !["ASC", "DESC"].includes(c.direction))) throw new Error("Choose ASC or DESC for each column.");
  const quote = (value: string) => quoteIdentifier(engine, value);
  const target = [schema, table].filter(Boolean).map(quote).join(".");
  // SQLite qualifies the index, and forbids a schema on the ON target.
  const index = engine === "sqlite" && schema ? `${quote(schema)}.${quote(name.trim())}` : quote(name.trim());
  const on = engine === "sqlite" ? quote(table) : target;
  return `CREATE ${unique ? "UNIQUE " : ""}INDEX ${index}\nON ${on} (${columns.map(c => `${quote(c.name)} ${c.direction}`).join(", ")});`;
}

export function dropIndexSQL(engine: string, schema: string, table: string, name: string): string {
  if (!supportsIndexSQL(engine)) throw new Error("Index scripts are unavailable for this engine.");
  const quote = (value: string) => quoteIdentifier(engine, value);
  const target = [schema, table].filter(Boolean).map(quote).join(".");
  if (["mysql", "mariadb", "mssql", "sqlserver"].includes(engine)) return `DROP INDEX ${quote(name)} ON ${target};`;
  return `DROP INDEX ${[schema, name].filter(Boolean).map(quote).join(".")};`;
}
