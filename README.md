# Rowset

**A local database workspace with a browser GUI and a database-native shell.** Query, explore and manage your databases with policies before execution, an audit trail, and a recovery path for supported writes.

[Website](https://rowset.dev) · [Download](https://github.com/rowsetdev/rowset-studio/releases) · [Full guide](docs/usage.md) · [Feature inventory & limits](docs/features.md)

## Policies, recovery and audit

- **Block risky SQL before it runs:** UPDATE/DELETE without an effective WHERE, DROP and TRUNCATE are blocked by default. Enable an optional SELECT-without-WHERE restriction.
- **Set your own policies:** restrict a table, schema, statement type (including DDL/ALTER), or write hours; cap returned rows and set query timeouts. Apply connection-level read-only mode.
- **Capture rows before a write:** Studio's internal row backups save eligible UPDATE/DELETE data before execution when enabled; the Studio preference is on by default.
- **Recover after a mistake:** restore a captured backup from **Activity → Row backups**, or open the generated restore script to review it—even after the original change was committed.
- **Roll back an open transaction:** Studio also has explicit Commit/Rollback. Transaction rollback and restoring a saved row backup are separate recovery tools.
- **Keep an internal audit trail:** see who ran which query, when, against which connection; its result/status, returned or affected rows, duration, and policy decision. Policies and activity recording use the same Core for GUI and shell.

Backups cover supported operations, not arbitrary database changes or dropped schemas. SQL captures are bounded to 10,000 rows / 64 MiB; operation, engine and key requirements apply. [Recovery limits](docs/features.md#recovery-and-client-boundaries).

## Features

| Area | Available today |
| --- | --- |
| Browser + terminal | Studio opens in the default browser; `rowsetsh` uses the selected database's supported native syntax. macOS, Windows and Linux launchers. |
| SQL editor | Syntax colors, schema-aware table/column and alias autocomplete, formatting, parameters, statement/selection/script execution, cancellation and multiple results. |
| Result charts | Twelve chart types from any result, with grouping, time buckets, stacking and PNG/SVG/CSV export; a result the row limit cut short is aggregated in full in the database on the SQL engines. |
| Shell workspace | Connection/database switching, tabs, background queries, completion, result export, help/status and a scrollable transcript. Native SQL for schema changes. |
| Persistent work | Restored tabs and query drafts; per-connection searchable history and named queries shared between Studio and shell. |
| Execution plans | Estimated plans and supported actual-plan analysis, with Studio visualization where available. |
| Schema explorer | Databases, schemas, tables/views, materialized views, routines with parameters, triggers, sequences, types, extensions, synonyms, columns, keys, indexes, references, comments and DDL. |
| Schema management | Studio table/column/index builders prepare editable SQL before execution. |
| Comparison | Schema comparison and row-level data comparison with selected comparison keys. |
| ER diagrams | Explore table relationships and foreign keys visually. |
| Data editing | Review generated UPDATE statements before applying supported result-grid edits. |
| Import/export | CSV import with preview/column mapping; CSV, JSON, SQL/CQL and Parquet exports according to engine support. |
| DuckDB datasets | Query CSV, JSON or Parquet files with SQL; save results as Parquet in a DuckDB-enabled build. |
| Query watch | Studio auto-refresh at **3, 5, 10 or 30 seconds** for eligible queries—like `watch -n3`. |
| Query scheduler | Core runs saved read queries on daily/weekly schedules or intervals of **5 minutes or more**, with CSV/JSON result files. |
| Multi-connection runs | Run statements across selected connections with controlled concurrency and per-target results. |
| Primary/replica routing | Multiple nodes per connection, role detection and node selection; secondary targets remain read-only. |
| Notebooks | Markdown and SQL cells, encrypted autosave, query reuse and Markdown/SQL export. |
| AI assistant | Generate queries from schema, explain/rewrite SQL, suggest indexes and diagnose errors using a configured provider. Off until configured. |
| Connections & local storage | Connection URLs, TLS/client certificates, SSH tunnels, environment labels; credentials and saved workspace data encrypted locally. |

Capabilities vary by engine and client. Studio provides visual tools, manual transactions, row-backup controls and query watch; shell emphasizes native commands, policies, audit and keyboard workflows. [Exact client boundaries](docs/features.md#recovery-and-client-boundaries).

## Databases

- **SQL:** PostgreSQL, MySQL, MariaDB, SQL Server, CockroachDB, SQLite, DuckDB, ClickHouse.
- **NoSQL:** MongoDB, Redis, Valkey, Cassandra, Elasticsearch.
- Shell syntax follows the selected database within Core's supported command set; it does not embed every vendor's complete shell.

## Install

**macOS / Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/rowsetdev/rowset-studio/main/install.sh | sh
```

**Homebrew (macOS / Linux)**

```sh
brew install rowsetdev/tap/rowset
```

**Windows · PowerShell**

```powershell
irm https://raw.githubusercontent.com/rowsetdev/rowset-studio/main/install.ps1 | iex
```

- Installs the latest release for the current user and verifies the archive checksum. Run again to update; with Homebrew, `brew upgrade rowset`.
- Features describe current source; a published release may be older. [Installation and uninstall](docs/usage.md#install).

## Use

```sh
rowset open                                      # browser GUI
rowsetsh                                         # choose a saved connection
rowsetsh --connection "PostgreSQL Lite"           # open a connection directly
rowset connections                               # list saved connections
rowset query --connection NAME --file query.sql   # noninteractive query
rowset start                                     # Core without opening Studio
rowset restart                                   # restart Core
rowset stop                                      # stop Core; roll back open transactions
```

- Core starts on demand and keeps running after you close Studio or shell.
- Prompt: `PostgreSQL Lite [postgres · rowset@rowset_demo]>`.
- **Enter** runs · **Tab** completes · **Shift+Enter / Alt+Enter** adds a line.
- **F1** help · **F4** schema · **F7** history · **F9** saved queries · **Ctrl+T** new tab · **F6** switch tab.

## Develop

```sh
(cd rowset-studio && npm ci)
sh scripts/build-local-binary.sh
(cd rowset-core && go vet ./... && go test ./...)
(cd rowset-studio && npm run lint && npm test)
```

- Output: `dists/local/rowset` and `rowsetsh`.
- Requirements: [Go](rowset-core/go.mod), Node.js/npm; native DuckDB builds also need a C/C++ toolchain.
- [Build and extension guide](docs/usage.md#build-from-source) · [PolyForm Noncommercial license](LICENSE).
