# Rowset feature inventory

This inventory covers the local Rowset distribution. It maps public feature claims to the implementation and separates the browser GUI, shell and Core. Engine support and database permissions still determine what can run.

## Prevention, recovery and visibility

| Feature | Where it works | Implementation |
| --- | --- | --- |
| Block UPDATE/DELETE without effective WHERE | Core, including Studio and shell requests; default on | `rowset-core/internal/api/policies.go`, `rowset-core/internal/policy/policy.go` |
| Block DROP and TRUNCATE | Core; default on; ALTER … DROP is included in DROP detection | `rowset-core/sqlguard/parser.go`, `rowset-core/internal/policy/policy.go` |
| Restrict SELECT without WHERE | Optional Core policy; constant SELECTs remain allowed | `rowset-core/internal/api/policies.go` |
| Custom policies | Table/schema/statement blocks, result caps, write time windows; DDL rule includes ALTER | `rowset-core/internal/api/policies.go` |
| Query timeout and read-only connections | Core; connection and policy controls | `rowset-core/internal/api/governance.go`, `rowset-core/internal/api/connections.go` |
| Capture and restore row backups | Studio requests capture; Core stores/restores eligible operations | `rowset-studio/src/lib/preferences.ts`, `rowset-core/internal/api/rowbackup*.go` |
| Manual transactions | Studio Commit/Rollback on supported engines | `rowset-core/internal/api/transactions.go`, `rowset-core/internal/api/mongo_transactions.go` |
| Audit and history | Core records statement, identity, connection, time, status, row counts, duration and policy outcome | `rowset-core/internal/api/query.go`, `rowset-core/internal/activity/activity.go` |

## Querying and daily workflows

| Feature | Client / scope | Implementation |
| --- | --- | --- |
| Native database input | Shell and Studio editor: SQL/CQL scripts statement by statement, MongoDB shell methods (including index and collection DDL), redis-cli data commands, Kibana Dev Tools requests for Elasticsearch | `rowset-core/internal/app/cli.go`, `cli_script.go`, `cli_shell_commands.go`, `cli_mongo_shell.go`, `rowset-core/internal/api/redis_command.go`, `elasticsearch_request.go`, `mongo_ddl.go` |
| Smart completion and colors | Studio SQL editor; shell SQL and engine-aware suggestions | `rowset-studio/src/features/editor/sqlCompletions.ts`, `rowset-core/internal/app/cli_shell_completion.go`, `cli_shell_highlight.go` |
| Tabs, drafts, history and named queries | Both clients; shared history/named queries, client-specific workspaces | `rowset-core/internal/api/workspace.go`, `rowset-core/internal/app/cli_shell_workspace.go` |
| Execution plans | Studio estimated/actual visualization according to engine capability, MongoDB find/aggregate included; native EXPLAIN output in shell | `rowset-core/internal/engine/capabilities.go`, `rowset-core/internal/engine/mongodb_explain.go`, `rowset-studio/src/features/plan/` |
| Formatting, parameters, multiple statements/results | Studio editor; shell and `rowset query` run scripts statement by statement (SQL Server by `GO` batch) and print every result set | `rowset-studio/src/features/editor/EditorPage.tsx`, `rowset-core/internal/api/query.go`, `rowset-core/internal/app/cli_script.go` |
| Result charts | Studio; bar, line, area, scatter, bubble, pie, donut, histogram, box plot, heatmap, stock (OHLC) and range area from any result, with grouping, time buckets, stacking, dual axes and PNG/SVG/CSV export. A result the row limit cut short is aggregated in full in DuckDB, PostgreSQL, CockroachDB, SQLite, MySQL, MariaDB, SQL Server and ClickHouse; other engines chart the loaded rows | `rowset-studio/src/features/chart/` |
| Cancellation and background work | Shell background tabs; Studio cancellation and per-tab state | `rowset-core/internal/app/cli_shell.go`, `rowset-studio/src/features/editor/EditorPage.tsx` |
| Query watch every 3/5/10/30 seconds | Studio active-tab auto-refresh for eligible queries; stops overlapping runs | `rowset-studio/src/features/editor/RunToolbar.tsx`, `EditorPage.tsx` |
| Scheduled query exports | Core while running: daily, weekly or 5-minute–7-day intervals; CSV/JSON output | `rowset-core/internal/api/schedule.go`, `scheduler.go` |
| Multi-connection execution | Studio; controlled concurrency, policies per target | `rowset-core/internal/api/multirun.go` |
| Notebooks and saved snippets | Studio Markdown/SQL notebooks; named queries available in shell too; built-in server diagnostics (sessions, blocking, table sizes, slowest statements, database sizes, roles and privileges, cancel/end a session) for PostgreSQL, MySQL, MariaDB, SQL Server, ClickHouse, Elasticsearch, Redis/Valkey | `rowset-studio/src/features/notebooks/`, `rowset-studio/src/features/editor/diagnostics.ts`, `rowset-core/internal/app/cli_shell_history.go` |
| Optional AI assistant | Studio; query generation, explanation/rewriting, index suggestions and error diagnosis | `rowset-studio/src/features/ai/` |

## Databases and data tools

| Feature | Scope | Implementation |
| --- | --- | --- |
| Schema explorer | Both clients; engine metadata availability applies | `rowset-core/internal/engine/schema.go`, `rowset-core/internal/app/cli_shell_catalog.go` |
| Table/column/index SQL builders | Studio; reviewed SQL uses ordinary policy-checked execution | `rowset-studio/src/features/editor/SchemaEditor.tsx`, `TableInspector.tsx` |
| Schema and row-level data comparison | Studio; configurable targets and comparison keys | `rowset-studio/src/features/editor/SchemaComparePage.tsx`, `DataComparePage.tsx` |
| ER diagrams | Studio table relationships / foreign keys | `rowset-studio/src/features/diagram/ErDiagramPage.tsx` |
| Result-grid value display | Studio; NULL, numbers, booleans, dates and a JSON tree; copies and exports keep the stored value | `rowset-studio/src/features/editor/cellFormat.ts`, `CellValue.tsx`, `JsonTree.tsx` |
| Result-grid settings | Studio; row density and thousand separator per user, in the local store | `rowset-studio/src/features/editor/GridSettingsMenu.tsx`, `rowset-core/internal/api/gridsettings.go` |
| Connections in the Explorer | Studio; add, edit, duplicate and delete over the editor | `rowset-studio/src/features/editor/ExplorerPanel.tsx` |
| Result-grid row editing | Studio on supported single-table result origins; generated SQL review | `rowset-studio/src/features/editor/ResultsGrid.tsx` |
| CSV imports and data exports | Studio mapping/preview; shell/CLI result export; MongoDB whole-collection JSON/CSV export; formats depend on engine | `rowset-core/internal/api/csvimport.go`, `export.go`, `rowset-core/internal/engine/mongodb_export.go`, `rowset-core/internal/app/cli_shell_tools.go` |
| DuckDB file datasets | Studio and CLI CSV/JSON/Parquet import, SQL querying, Parquet export | `rowset-core/internal/api/dataset.go`, `rowset-core/internal/engine/duckdb_dataset.go` |
| Primary/replica routing | Configured multi-node connections; role detection and read-only secondary targets | `rowset-core/internal/api/query.go`, `rowset-core/internal/engine/` |
| TLS, SSH and local credentials | Connection controls; encrypted personal store | `rowset-core/internal/api/connection_secrets.go`, `rowset-core/internal/store/` |

## Recovery and client boundaries

- **Transaction rollback:** undoes uncommitted work in Studio's manual transaction mode. It is not a post-commit recovery mechanism.
- **Row restore:** uses a backup captured before an eligible write. Studio's capture preference defaults on and can be disabled. Restore can run after commit, or be opened as a script for review.
- SQL captures are limited to **10,000 rows and 64 MiB**. Operation shape, keys, data types, permissions and engine support matter. A supported UPDATE restore needs a usable primary key. This is not a full-database backup or a universal undo for DDL, DROP or TRUNCATE.
- Engine-specific document/key backup operations have their own limits. Concurrent changes must be considered when reviewing a restore.
- **Current shell boundary:** shell requests go through Core's policies and audit, but shell execution currently does not request Studio's row-backup capture. Manual transaction controls and 3-second watch are Studio features, not shell commands.
- **SQL Server scripts:** Studio and the shell separate batches on standalone `GO` lines; Studio shows each result set as a result tab, the shell prints them one after another.
- **Watch versus scheduler:** 3-second repetition belongs to Studio auto-refresh. Scheduled exports have a minimum five-minute interval and require Core to be running.
- **ALTER restrictions:** a custom `deny_statement: ddl` rule covers ALTER and other DDL. There is no separately advertised ALTER-only built-in switch.
- **AI:** disabled until configured. Enabling a provider can send the supplied prompt, schema and query context to that provider; local-first does not mean an enabled AI provider is offline.
- **Availability:** this inventory describes current source. Check release notes if installed packages predate a feature. Shared-server-only products are outside this public feature inventory.
