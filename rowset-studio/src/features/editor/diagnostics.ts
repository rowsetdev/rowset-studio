// Built-in diagnostic queries, the ones pgAdmin's dashboard, MySQL
// Workbench's client connections and SSMS's activity monitor show: who is
// connected and what they run, who blocks whom, which tables take the
// space, and how to cancel or end a session. They are inserted into the
// editor and run like any other query, so the connection's policies, roles
// and audit apply to them; cancelling or ending a session is governed as
// DDL. {{pid}} and {{id}} are query parameters the editor asks for. Role
// and privilege listings stand in for pgAdmin's Login/Group Roles and
// Workbench's Users and Privileges.
export interface DiagnosticSnippet { name: string; sql: string }

const postgres: DiagnosticSnippet[] = [
  {
    name: "Sessions and running queries",
    sql: `SELECT pid, usename AS user_name, datname AS database_name, client_addr, application_name, state,
       now() - query_start AS running_for, wait_event_type, wait_event, left(query, 500) AS query
FROM pg_stat_activity
WHERE backend_type = 'client backend' AND pid <> pg_backend_pid()
ORDER BY query_start NULLS LAST;`,
  },
  {
    name: "Blocked and blocking sessions",
    sql: `SELECT blocked.pid AS blocked_pid, blocked.usename AS blocked_user, now() - blocked.query_start AS waiting_for,
       left(blocked.query, 300) AS blocked_query, blocking.pid AS blocking_pid, blocking.usename AS blocking_user,
       blocking.state AS blocking_state, left(blocking.query, 300) AS blocking_query
FROM pg_stat_activity AS blocked
CROSS JOIN LATERAL unnest(pg_blocking_pids(blocked.pid)) AS holder(pid)
JOIN pg_stat_activity AS blocking ON blocking.pid = holder.pid
ORDER BY waiting_for DESC;`,
  },
  {
    name: "Largest tables",
    sql: `SELECT n.nspname AS schema_name, c.relname AS table_name, c.reltuples::bigint AS estimated_rows,
       pg_size_pretty(pg_total_relation_size(c.oid)) AS total_size, pg_size_pretty(pg_relation_size(c.oid)) AS data_size,
       pg_size_pretty(pg_indexes_size(c.oid)) AS index_size
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'
ORDER BY pg_total_relation_size(c.oid) DESC
LIMIT 50;`,
  },
  {
    name: "Dead rows and vacuum",
    sql: `SELECT schemaname AS schema_name, relname AS table_name, n_live_tup AS live_rows, n_dead_tup AS dead_rows,
       last_vacuum, last_autovacuum, last_analyze, last_autoanalyze
FROM pg_stat_user_tables
ORDER BY n_dead_tup DESC
LIMIT 50;`,
  },
  {
    name: "Unused indexes",
    sql: `SELECT s.schemaname AS schema_name, s.relname AS table_name, s.indexrelname AS index_name, s.idx_scan AS scans,
       pg_size_pretty(pg_relation_size(s.indexrelid)) AS index_size
FROM pg_stat_user_indexes AS s
JOIN pg_index AS i ON i.indexrelid = s.indexrelid
WHERE s.idx_scan = 0 AND NOT i.indisunique AND NOT i.indisprimary
ORDER BY pg_relation_size(s.indexrelid) DESC;`,
  },
  {
    name: "Slowest statements",
    sql: `-- Needs the pg_stat_statements extension (shared_preload_libraries, then CREATE EXTENSION pg_stat_statements).
SELECT calls, round(total_exec_time::numeric, 1) AS total_ms, round(mean_exec_time::numeric, 2) AS mean_ms,
       round(max_exec_time::numeric, 2) AS max_ms, rows, shared_blks_hit, shared_blks_read, left(query, 500) AS query
FROM pg_stat_statements
ORDER BY total_exec_time DESC
LIMIT 50;`,
  },
  {
    name: "Long-running and idle transactions",
    sql: `SELECT pid, usename AS user_name, datname AS database_name, state, now() - xact_start AS transaction_age,
       now() - state_change AS in_state_for, left(query, 300) AS last_query
FROM pg_stat_activity
WHERE xact_start IS NOT NULL AND pid <> pg_backend_pid()
ORDER BY xact_start;`,
  },
  {
    name: "Database sizes",
    sql: `SELECT datname AS database_name, pg_size_pretty(pg_database_size(datname)) AS size, numbackends AS connections,
       round(100.0 * blks_hit / nullif(blks_hit + blks_read, 0), 2) AS cache_hit_pct, xact_commit, xact_rollback, deadlocks
FROM pg_stat_database
WHERE datname IS NOT NULL
ORDER BY pg_database_size(datname) DESC;`,
  },
  {
    name: "Settings changed from defaults",
    sql: `SELECT name, setting, unit, source, pending_restart, short_desc
FROM pg_settings
WHERE source NOT IN ('default', 'override')
ORDER BY name;`,
  },
  {
    name: "Roles and attributes",
    sql: `SELECT r.rolname AS role_name, r.rolcanlogin AS can_login, r.rolsuper AS superuser, r.rolcreatedb AS create_db,
       r.rolcreaterole AS create_role, r.rolreplication AS replication, r.rolbypassrls AS bypass_rls,
       r.rolconnlimit AS connection_limit, r.rolvaliduntil AS valid_until,
       ARRAY(SELECT g.rolname FROM pg_auth_members AS m JOIN pg_roles AS g ON g.oid = m.roleid WHERE m.member = r.oid ORDER BY 1) AS member_of
FROM pg_roles AS r
WHERE r.rolname !~ '^pg_'
ORDER BY r.rolname;`,
  },
  {
    name: "Table privileges",
    sql: `SELECT grantee, table_schema, table_name, string_agg(privilege_type, ', ' ORDER BY privilege_type) AS privileges
FROM information_schema.role_table_grants
WHERE table_schema NOT IN ('pg_catalog', 'information_schema')
GROUP BY grantee, table_schema, table_name
ORDER BY table_schema, table_name, grantee;`,
  },
  { name: "Cancel a session's query", sql: "SELECT pg_cancel_backend({{pid}});" },
  { name: "End a session", sql: "SELECT pg_terminate_backend({{pid}});" },
];

const mysqlSessions: DiagnosticSnippet = {
  name: "Sessions and running queries",
  sql: `SELECT ID AS id, USER AS user_name, HOST AS host, DB AS database_name, COMMAND AS command, TIME AS seconds,
       STATE AS state, LEFT(INFO, 500) AS query
FROM information_schema.PROCESSLIST
WHERE ID <> CONNECTION_ID()
ORDER BY TIME DESC;`,
};

const mysqlTables: DiagnosticSnippet = {
  name: "Largest tables",
  sql: `SELECT TABLE_SCHEMA AS schema_name, TABLE_NAME AS table_name, TABLE_ROWS AS estimated_rows,
       ROUND(DATA_LENGTH / 1048576, 1) AS data_mb, ROUND(INDEX_LENGTH / 1048576, 1) AS index_mb,
       ROUND((DATA_LENGTH + INDEX_LENGTH) / 1048576, 1) AS total_mb
FROM information_schema.TABLES
WHERE TABLE_TYPE = 'BASE TABLE' AND TABLE_SCHEMA NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema')
ORDER BY DATA_LENGTH + INDEX_LENGTH DESC
LIMIT 50;`,
};

// information_schema privilege tables read the same on MySQL and MariaDB.
// MySQL caps GROUP_CONCAT at 1,024 bytes by default and cuts root's list
// short without an error, so it collects privileges with JSON_ARRAYAGG;
// MariaDB's cap is 1 MB.
function accountPrivileges(aggregate: (column: string) => string): DiagnosticSnippet[] {
  return [
    {
      name: "Accounts and global privileges",
      sql: `SELECT GRANTEE AS account, ${aggregate("PRIVILEGE_TYPE")} AS privileges, MAX(IS_GRANTABLE) AS can_grant
FROM information_schema.USER_PRIVILEGES
GROUP BY GRANTEE
ORDER BY GRANTEE;`,
    },
    {
      name: "Database privileges",
      sql: `SELECT GRANTEE AS account, TABLE_SCHEMA AS database_name, ${aggregate("PRIVILEGE_TYPE")} AS privileges
FROM information_schema.SCHEMA_PRIVILEGES
GROUP BY GRANTEE, TABLE_SCHEMA
ORDER BY TABLE_SCHEMA, GRANTEE;`,
    },
  ];
}
// Statement digests need performance_schema, on by default in MySQL and off
// in MariaDB (performance_schema=ON in the server config).
const mysqlStatements: DiagnosticSnippet = {
  name: "Slowest statements",
  sql: `SELECT COUNT_STAR AS calls, ROUND(SUM_TIMER_WAIT / 1e9, 1) AS total_ms, ROUND(AVG_TIMER_WAIT / 1e9, 2) AS mean_ms,
       ROUND(MAX_TIMER_WAIT / 1e9, 2) AS max_ms, SUM_ROWS_EXAMINED AS rows_examined, SUM_ROWS_SENT AS rows_sent,
       SUM_NO_INDEX_USED AS without_index, SCHEMA_NAME AS database_name, LEFT(DIGEST_TEXT, 500) AS statement
FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST_TEXT IS NOT NULL
ORDER BY SUM_TIMER_WAIT DESC
LIMIT 50;`,
};

const mysqlDatabases: DiagnosticSnippet = {
  name: "Database sizes",
  sql: `SELECT table_schema AS database_name, COUNT(*) AS table_count, ROUND(SUM(data_length) / 1048576, 1) AS data_mb,
       ROUND(SUM(index_length) / 1048576, 1) AS index_mb, ROUND(SUM(data_free) / 1048576, 1) AS free_mb
FROM information_schema.tables
WHERE table_schema NOT IN ('mysql', 'information_schema', 'performance_schema', 'sys')
GROUP BY table_schema
ORDER BY SUM(data_length + index_length) DESC;`,
};

const mysqlStatus: DiagnosticSnippet = {
  name: "Connections, threads and buffer pool",
  sql: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value
FROM performance_schema.global_status
WHERE VARIABLE_NAME IN ('Uptime', 'Threads_connected', 'Threads_running', 'Max_used_connections', 'Aborted_connects',
  'Slow_queries', 'Questions', 'Innodb_buffer_pool_read_requests', 'Innodb_buffer_pool_reads', 'Innodb_row_lock_waits',
  'Innodb_deadlocks', 'Created_tmp_disk_tables')
ORDER BY VARIABLE_NAME;`,
};

const mysqlPrivileges = accountPrivileges(column => `JSON_ARRAYAGG(${column})`);
const mariadbPrivileges = accountPrivileges(column => `GROUP_CONCAT(${column} ORDER BY ${column} SEPARATOR ', ')`);

const mysqlKill: DiagnosticSnippet[] = [
  { name: "Cancel a session's query", sql: "KILL QUERY {{id}};" },
  { name: "End a session", sql: "KILL {{id}};" },
];

const mysql: DiagnosticSnippet[] = [
  mysqlSessions,
  {
    name: "Blocked and blocking sessions",
    sql: `SELECT waiting_pid, wait_age, locked_table, locked_index, waiting_query, blocking_pid, blocking_query
FROM sys.innodb_lock_waits
ORDER BY wait_age_secs DESC;`,
  },
  mysqlTables,
  mysqlDatabases,
  mysqlStatements,
  mysqlStatus,
  ...mysqlPrivileges,
  ...mysqlKill,
];

const mariadb: DiagnosticSnippet[] = [
  mysqlSessions,
  {
    name: "Blocked and blocking sessions",
    sql: `SELECT waiting.trx_mysql_thread_id AS waiting_id, TIMESTAMPDIFF(SECOND, waiting.trx_wait_started, NOW()) AS waiting_seconds,
       LEFT(waiting.trx_query, 300) AS waiting_query, blocking.trx_mysql_thread_id AS blocking_id,
       LEFT(blocking.trx_query, 300) AS blocking_query
FROM information_schema.INNODB_LOCK_WAITS AS w
JOIN information_schema.INNODB_TRX AS waiting ON waiting.trx_id = w.requesting_trx_id
JOIN information_schema.INNODB_TRX AS blocking ON blocking.trx_id = w.blocking_trx_id
ORDER BY waiting_seconds DESC;`,
  },
  mysqlTables,
  mysqlDatabases,
  mysqlStatements,
  { ...mysqlStatus, sql: mysqlStatus.sql.replaceAll("performance_schema.global_status", "information_schema.GLOBAL_STATUS") },
  ...mariadbPrivileges,
  ...mysqlKill,
];

const sqlserver: DiagnosticSnippet[] = [
  {
    name: "Sessions and running queries",
    sql: `SELECT s.session_id, s.login_name, DB_NAME(s.database_id) AS database_name, s.host_name, s.program_name, s.status,
       r.status AS request_status, r.blocking_session_id, r.wait_type,
       DATEDIFF(SECOND, r.start_time, SYSDATETIME()) AS running_seconds, SUBSTRING(t.text, 1, 500) AS query
FROM sys.dm_exec_sessions AS s
LEFT JOIN sys.dm_exec_requests AS r ON r.session_id = s.session_id
OUTER APPLY sys.dm_exec_sql_text(r.sql_handle) AS t
WHERE s.is_user_process = 1 AND s.session_id <> @@SPID
ORDER BY running_seconds DESC;`,
  },
  {
    name: "Blocked and blocking sessions",
    sql: `SELECT r.session_id AS blocked_session, r.blocking_session_id AS blocking_session, r.wait_type, r.wait_time AS wait_ms,
       DB_NAME(r.database_id) AS database_name, SUBSTRING(t.text, 1, 500) AS blocked_query
FROM sys.dm_exec_requests AS r
OUTER APPLY sys.dm_exec_sql_text(r.sql_handle) AS t
WHERE r.blocking_session_id <> 0
ORDER BY r.wait_time DESC;`,
  },
  {
    name: "Largest tables",
    sql: `SELECT TOP (50) sc.name AS schema_name, tb.name AS table_name,
       SUM(CASE WHEN p.index_id IN (0, 1) THEN p.row_count ELSE 0 END) AS row_count,
       CAST(SUM(p.reserved_page_count) * 8 / 1024.0 AS decimal(12, 1)) AS reserved_mb
FROM sys.dm_db_partition_stats AS p
JOIN sys.tables AS tb ON tb.object_id = p.object_id
JOIN sys.schemas AS sc ON sc.schema_id = tb.schema_id
GROUP BY sc.name, tb.name
ORDER BY reserved_mb DESC;`,
  },
  {
    name: "Top queries by CPU",
    sql: `-- Plans in cache since they were compiled; needs VIEW SERVER STATE.
SELECT TOP (50) qs.execution_count AS calls, qs.total_worker_time / 1000 AS total_cpu_ms,
       qs.total_worker_time / qs.execution_count / 1000 AS mean_cpu_ms, qs.total_elapsed_time / 1000 AS total_ms,
       qs.total_logical_reads AS logical_reads, qs.last_execution_time, DB_NAME(t.dbid) AS database_name,
       SUBSTRING(t.text, qs.statement_start_offset / 2 + 1,
         (CASE qs.statement_end_offset WHEN -1 THEN DATALENGTH(t.text) ELSE qs.statement_end_offset END - qs.statement_start_offset) / 2 + 1) AS statement
FROM sys.dm_exec_query_stats AS qs
CROSS APPLY sys.dm_exec_sql_text(qs.sql_handle) AS t
ORDER BY qs.total_worker_time DESC;`,
  },
  {
    name: "Missing index suggestions",
    sql: `-- The optimizer's suggestions since the last restart; review before creating any of them.
SELECT TOP (50) DB_NAME(d.database_id) AS database_name, d.statement AS table_name, d.equality_columns, d.inequality_columns,
       d.included_columns, s.user_seeks, s.user_scans, CAST(s.avg_total_user_cost AS decimal(18, 2)) AS avg_query_cost,
       s.avg_user_impact AS improvement_pct, s.last_user_seek
FROM sys.dm_db_missing_index_details AS d
JOIN sys.dm_db_missing_index_groups AS g ON g.index_handle = d.index_handle
JOIN sys.dm_db_missing_index_group_stats AS s ON s.group_handle = g.index_group_handle
ORDER BY s.avg_total_user_cost * s.avg_user_impact * (s.user_seeks + s.user_scans) DESC;`,
  },
  {
    name: "Wait statistics",
    sql: `SELECT TOP (30) wait_type, waiting_tasks_count, wait_time_ms, max_wait_time_ms, signal_wait_time_ms,
       CAST(100.0 * wait_time_ms / SUM(wait_time_ms) OVER () AS decimal(5, 2)) AS pct
FROM sys.dm_os_wait_stats
WHERE waiting_tasks_count > 0 AND wait_type NOT LIKE 'SLEEP%' AND wait_type NOT LIKE '%QUEUE%' AND wait_type NOT LIKE 'XE_%'
  AND wait_type NOT LIKE 'BROKER_%' AND wait_type NOT LIKE 'HADR_%' AND wait_type NOT LIKE 'SQLTRACE%'
  AND wait_type NOT IN ('CHECKPOINT_QUEUE', 'WAITFOR', 'DIRTY_PAGE_POLL', 'LAZYWRITER_SLEEP', 'SP_SERVER_DIAGNOSTICS_SLEEP')
ORDER BY wait_time_ms DESC;`,
  },
  {
    name: "Database sizes",
    sql: `SELECT d.name AS database_name, d.state_desc, d.recovery_model_desc,
       CAST(SUM(CASE WHEN f.type = 0 THEN f.size END) * 8 / 1024.0 AS decimal(18, 1)) AS data_mb,
       CAST(SUM(CASE WHEN f.type = 1 THEN f.size END) * 8 / 1024.0 AS decimal(18, 1)) AS log_mb
FROM sys.databases AS d
JOIN sys.master_files AS f ON f.database_id = d.database_id
GROUP BY d.name, d.state_desc, d.recovery_model_desc
ORDER BY SUM(f.size) DESC;`,
  },
  {
    name: "Logins and server roles",
    sql: `SELECT p.name AS login_name, p.type_desc, p.is_disabled, p.create_date,
       STRING_AGG(r.name, ', ') AS server_roles
FROM sys.server_principals AS p
LEFT JOIN sys.server_role_members AS m ON m.member_principal_id = p.principal_id
LEFT JOIN sys.server_principals AS r ON r.principal_id = m.role_principal_id
WHERE p.type IN ('S', 'U', 'G', 'E', 'X') AND p.name NOT LIKE '##%'
GROUP BY p.name, p.type_desc, p.is_disabled, p.create_date
ORDER BY p.name;`,
  },
  {
    name: "Database users and roles",
    sql: `SELECT u.name AS user_name, u.type_desc, u.default_schema_name, STRING_AGG(r.name, ', ') AS database_roles
FROM sys.database_principals AS u
LEFT JOIN sys.database_role_members AS m ON m.member_principal_id = u.principal_id
LEFT JOIN sys.database_principals AS r ON r.principal_id = m.role_principal_id
WHERE u.type IN ('S', 'U', 'G', 'E', 'X') AND u.name NOT IN ('guest', 'INFORMATION_SCHEMA', 'sys') AND u.name NOT LIKE '##%'
GROUP BY u.name, u.type_desc, u.default_schema_name
ORDER BY u.name;`,
  },
  { name: "End a session", sql: "KILL {{id}};" },
];

const clickhouse: DiagnosticSnippet[] = [
  {
    name: "Running queries",
    sql: `SELECT query_id, user, elapsed, read_rows, formatReadableSize(memory_usage) AS memory, substring(query, 1, 500) AS query
FROM system.processes
ORDER BY elapsed DESC;`,
  },
  {
    name: "Largest tables",
    sql: `SELECT database, table, sum(rows) AS row_count, formatReadableSize(sum(bytes_on_disk)) AS size_on_disk
FROM system.parts
WHERE active
GROUP BY database, table
ORDER BY sum(bytes_on_disk) DESC
LIMIT 50;`,
  },
  {
    name: "Slowest recent queries",
    sql: `SELECT event_time, query_duration_ms, read_rows, formatReadableSize(read_bytes) AS read, formatReadableSize(memory_usage) AS memory,
       user, substring(query, 1, 500) AS query
FROM system.query_log
WHERE type = 'QueryFinish' AND event_time > now() - INTERVAL 1 DAY
ORDER BY query_duration_ms DESC
LIMIT 50;`,
  },
  {
    name: "Merges and mutations in progress",
    sql: `SELECT database, table, elapsed, round(progress * 100, 1) AS progress_pct, num_parts, is_mutation,
       formatReadableSize(total_size_bytes_compressed) AS size
FROM system.merges
ORDER BY elapsed DESC;`,
  },
  {
    name: "Disk usage",
    sql: `SELECT name, path, formatReadableSize(free_space) AS free, formatReadableSize(total_space) AS total,
       round(100 * (1 - free_space / total_space), 1) AS used_pct
FROM system.disks;`,
  },
  {
    name: "Users and grants",
    sql: `SELECT user_name, role_name, access_type, database, table, column, is_partial_revoke, grant_option
FROM system.grants
ORDER BY user_name, role_name, access_type;`,
  },
];

// Kibana's Stack Monitoring and Dev Tools basics, as Dev Tools requests the
// editor runs: all are reads.
const elasticsearch: DiagnosticSnippet[] = [
  { name: "Cluster health", sql: "GET /_cluster/health" },
  { name: "Largest indices", sql: "GET /_cat/indices?v&s=store.size:desc&h=health,status,index,docs.count,docs.deleted,store.size,pri,rep" },
  { name: "Unassigned shards", sql: "GET /_cat/shards?v&h=index,shard,prirep,state,unassigned.reason,node&s=state" },
  { name: "Running searches", sql: "GET /_tasks?actions=*search*&detailed=true&group_by=none" },
  { name: "Nodes: heap, CPU, disk", sql: "GET /_cat/nodes?v&h=name,node.role,heap.percent,ram.percent,cpu,load_1m,disk.used_percent" },
];

// Redis Insight's and redis-cli's basics, as commands the editor runs: Core
// allows only their read-only subcommands.
const redis: DiagnosticSnippet[] = [
  { name: "Server info", sql: "INFO" },
  { name: "Keys per database", sql: "INFO keyspace" },
  { name: "Memory", sql: "MEMORY STATS" },
  { name: "Slow log", sql: "SLOWLOG GET 50" },
  { name: "Connected clients", sql: "CLIENT LIST" },
  { name: "Latency spikes", sql: "LATENCY LATEST" },
];

// Core names SQL Server "mssql"; connection URLs say "sqlserver".
const byEngine: Record<string, DiagnosticSnippet[]> = { postgres, mysql, mariadb, sqlserver, mssql: sqlserver, clickhouse, elasticsearch, redis, valkey: redis };

export function diagnosticSnippets(engine: string | undefined): DiagnosticSnippet[] {
  return byEngine[engine ?? ""] ?? [];
}
