import { quoteIdentifier, sqlLiteral } from "./rowEdits.ts";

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

// A table's numbers as pgAdmin's Statistics tab, Workbench's Table Inspector
// and SSMS's Disk Usage report show them: size, row estimates, scans and
// maintenance times, then each index with its usage. Two read-only SELECTs,
// opened in a new tab like the maintenance script.
export function tableStatisticsQuery(engine: string, schema: string, table: string): string | null {
  const literal = (value: string) => sqlLiteral(engine, value);
  const name = literal(table);
  switch (engine) {
    case "postgres":
    case "postgresql": {
      const where = `schemaname = ${literal(schema || "public")} AND relname = ${name}`;
      return [
        `-- Statistics for ${[schema, table].filter(Boolean).join(".")}: counters since the last statistics reset.`,
        "SELECT n_live_tup AS live_rows, n_dead_tup AS dead_rows,",
        "  pg_size_pretty(pg_table_size(relid)) AS table_size, pg_size_pretty(pg_indexes_size(relid)) AS indexes_size, pg_size_pretty(pg_total_relation_size(relid)) AS total_size,",
        "  seq_scan, seq_tup_read, idx_scan, idx_tup_fetch, n_tup_ins AS inserted, n_tup_upd AS updated, n_tup_hot_upd AS hot_updated, n_tup_del AS deleted,",
        "  last_vacuum, last_autovacuum, last_analyze, last_autoanalyze, vacuum_count, autovacuum_count, analyze_count, autoanalyze_count",
        `FROM pg_stat_user_tables WHERE ${where};`,
        "",
        "SELECT indexrelname AS index, idx_scan AS scans, idx_tup_read AS entries_read, idx_tup_fetch AS rows_fetched, pg_size_pretty(pg_relation_size(indexrelid)) AS size",
        `FROM pg_stat_user_indexes WHERE ${where}`,
        "ORDER BY idx_scan, pg_relation_size(indexrelid) DESC;",
      ].join("\n");
    }
    case "mysql":
    case "mariadb": {
      const owner = schema ? literal(schema) : "DATABASE()";
      return [
        `-- Statistics for ${[schema, table].filter(Boolean).join(".")}. Row counts are InnoDB estimates; index reads and writes come from performance_schema (empty when it is off).`,
        "SELECT table_rows AS estimated_rows, ROUND(data_length / 1048576, 2) AS data_mb, ROUND(index_length / 1048576, 2) AS index_mb, ROUND(data_free / 1048576, 2) AS free_mb,",
        "  avg_row_length, auto_increment, engine, row_format, create_time, update_time, check_time",
        `FROM information_schema.tables WHERE table_schema = ${owner} AND table_name = ${name};`,
        "",
        "SELECT s.index_name, GROUP_CONCAT(s.column_name ORDER BY s.seq_in_index) AS key_columns, MIN(s.non_unique) = 0 AS is_unique, MAX(s.cardinality) AS cardinality,",
        "  MAX(u.count_read) AS index_reads, MAX(u.count_write) AS index_writes",
        "FROM information_schema.statistics s",
        "LEFT JOIN performance_schema.table_io_waits_summary_by_index_usage u",
        "  ON u.object_schema = s.table_schema AND u.object_name = s.table_name AND u.index_name = s.index_name",
        `WHERE s.table_schema = ${owner} AND s.table_name = ${name}`,
        "GROUP BY s.index_name ORDER BY s.index_name;",
      ].join("\n");
    }
    case "mssql":
    case "sqlserver": {
      const object = `OBJECT_ID(${literal([schema || "dbo", table].map(part => quoteIdentifier(engine, part)).join("."))})`;
      return [
        `-- Statistics for ${[schema, table].filter(Boolean).join(".")}. Index usage counts since the last restart; needs VIEW DATABASE STATE.`,
        "SELECT SUM(CASE WHEN index_id IN (0, 1) THEN row_count END) AS row_count,",
        "  CAST(SUM(reserved_page_count) * 8 / 1024.0 AS decimal(18, 2)) AS reserved_mb, CAST(SUM(used_page_count) * 8 / 1024.0 AS decimal(18, 2)) AS used_mb,",
        "  CAST(SUM(CASE WHEN index_id IN (0, 1) THEN used_page_count END) * 8 / 1024.0 AS decimal(18, 2)) AS data_mb,",
        "  CAST(SUM(CASE WHEN index_id > 1 THEN used_page_count END) * 8 / 1024.0 AS decimal(18, 2)) AS indexes_mb",
        `FROM sys.dm_db_partition_stats WHERE object_id = ${object};`,
        "",
        "SELECT i.name AS index_name, i.type_desc, i.is_unique, u.user_seeks, u.user_scans, u.user_lookups, u.user_updates, u.last_user_seek, u.last_user_scan,",
        "  STATS_DATE(i.object_id, i.index_id) AS statistics_updated,",
        "  (SELECT CAST(SUM(p.used_page_count) * 8 / 1024.0 AS decimal(18, 2)) FROM sys.dm_db_partition_stats p WHERE p.object_id = i.object_id AND p.index_id = i.index_id) AS used_mb",
        "FROM sys.indexes i",
        "LEFT JOIN sys.dm_db_index_usage_stats u ON u.object_id = i.object_id AND u.index_id = i.index_id AND u.database_id = DB_ID()",
        `WHERE i.object_id = ${object}`,
        "ORDER BY i.index_id;",
      ].join("\n");
    }
    case "clickhouse": {
      const where = `database = ${schema ? literal(schema) : "currentDatabase()"} AND table = ${name}`;
      return [
        `-- Statistics for ${[schema, table].filter(Boolean).join(".")}: active parts, then columns by compressed size.`,
        "-- Column sizes cover wide parts only: small (compact) parts store all columns in one file.",
        "SELECT sum(rows) AS rows, count() AS active_parts, formatReadableSize(sum(data_compressed_bytes)) AS compressed, formatReadableSize(sum(data_uncompressed_bytes)) AS uncompressed,",
        "  round(sum(data_uncompressed_bytes) / nullIf(sum(data_compressed_bytes), 0), 2) AS ratio, max(modification_time) AS last_modified",
        `FROM system.parts WHERE active AND ${where};`,
        "",
        "SELECT name AS column, type, formatReadableSize(data_compressed_bytes) AS compressed, formatReadableSize(data_uncompressed_bytes) AS uncompressed,",
        "  round(data_uncompressed_bytes / nullIf(data_compressed_bytes, 0), 2) AS ratio",
        `FROM system.columns WHERE ${where}`,
        "ORDER BY data_compressed_bytes DESC;",
      ].join("\n");
    }
  }
  return null;
}
