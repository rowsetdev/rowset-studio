import { quoteIdentifier } from "./rowEdits.ts";

// Table maintenance as pgAdmin's Maintenance dialog, Workbench's Table
// Maintenance and SSMS offer it: a script opened in a new tab, never run
// directly. The usual first step is live; heavier ones are commented out so
// the user picks them deliberately. Core classifies every statement as DDL,
// so read-only roles and approval policies apply.
export function maintenanceScript(engine: string, schema: string, table: string): string | null {
  const target = [schema, table].filter(Boolean).map(name => quoteIdentifier(engine, name)).join(".");
  const header = `-- Maintenance for ${[schema, table].filter(Boolean).join(".")}. Run the statement you need; uncomment the others to use them.`;
  switch (engine) {
    case "postgres":
    case "postgresql":
      return [
        header,
        "-- VACUUM cannot run inside a transaction: keep Auto-commit on.",
        `VACUUM (ANALYZE, VERBOSE) ${target};`,
        `-- ANALYZE ${target};`,
        `-- REINDEX TABLE ${target};`,
        `-- VACUUM FULL ${target}; -- rewrites the table and blocks reads and writes until done`,
      ].join("\n");
    case "mysql":
    case "mariadb":
      return [
        header,
        `ANALYZE TABLE ${target};`,
        `-- CHECK TABLE ${target};`,
        `-- OPTIMIZE TABLE ${target}; -- InnoDB rebuilds the table`,
      ].join("\n");
    case "mssql":
    case "sqlserver":
      return [
        header,
        `UPDATE STATISTICS ${target} WITH FULLSCAN;`,
        `-- ALTER INDEX ALL ON ${target} REORGANIZE;`,
        `-- ALTER INDEX ALL ON ${target} REBUILD; -- offline unless WITH (ONLINE = ON) on editions that support it`,
        `-- DBCC CHECKTABLE ('${target.replaceAll("'", "''")}');`,
      ].join("\n");
    case "sqlite":
      return [
        header,
        `ANALYZE ${target};`,
        `-- REINDEX ${target};`,
        "-- VACUUM; -- rebuilds the whole database file",
      ].join("\n");
    case "clickhouse":
      return [
        header,
        `OPTIMIZE TABLE ${target} FINAL; -- merges all parts; heavy on large tables`,
      ].join("\n");
  }
  return null;
}
