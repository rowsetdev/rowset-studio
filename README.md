# Rowset

A local-first database workspace: **Studio in your browser + `rowsetsh` in your terminal**, powered by one Core.

[Website](https://rowset.dev) · [Downloads](https://github.com/rowsetdev/rowset-studio/releases) · [Full guide](docs/usage.md)

## Features

- **Browser Studio:** opens in your default browser; application shortcuts on macOS, Windows and Linux.
- **Interactive shell:** saved connections, multiple tabs, background queries and cancellation.
- **SQL input:** syntax colors, table/column and alias autocomplete, native `CREATE` / `ALTER` commands.
- **MongoDB shell:** `db.collection.find()`, supported native methods, BSON-style output and collection/field suggestions.
- **Persistent workspace:** restored tabs, selected connections/databases and query drafts.
- **History & saved queries:** search by connection and reuse named queries in Studio or shell.
- **Schema explorer:** databases, schemas, tables/views, columns, indexes, references and DDL.
- **Studio management:** table/column/index SQL builders with editable previews before execution.
- **Query tools:** transactions, query plans, result filtering and supported row editing.
- **Compare:** schema/data comparison and relationship diagrams.
- **Files & exports:** CSV import; CSV/JSON/SQL exports; DuckDB CSV/JSON/Parquet datasets and Parquet export.
- **Shell utilities:** `\help`, `\status`, `\export`, `clear` and keyboard shortcuts.
- **Notebooks & schedules:** Markdown/SQL notebooks and scheduled read queries while Core runs.
- **Connection controls:** TLS, SSH tunnels, read-only mode and multi-node routing.
- **Policies & recovery:** query guardrails, activity records and supported row/document/key backups.
- **Optional SQL assistant:** configurable provider; disabled until configured.
- **Local storage:** saved credentials and workspace data encrypted on your computer.

Support varies by engine; see [capabilities and limits](docs/usage.md#supported-engines).

## Databases

- **SQL:** PostgreSQL, MySQL, MariaDB, SQL Server, CockroachDB, SQLite, DuckDB, ClickHouse.
- **NoSQL:** MongoDB, Redis, Valkey, Cassandra, Elasticsearch.
- DuckDB requires a DuckDB-enabled build. NoSQL shells expose the commands supported by Core, rather than embedding each vendor's full shell.

## Install

**macOS / Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/rowsetdev/rowset-studio/main/install.sh | sh
```

**Windows · PowerShell**

```powershell
irm https://raw.githubusercontent.com/rowsetdev/rowset-studio/main/install.ps1 | iex
```

- Installs the latest release for the current user; verifies the archive checksum.
- Run the installer again to update. Source changes may be newer than the latest release.
- [Installation details and uninstall](docs/usage.md#install).

## Use

```sh
rowset open                                      # Studio in the default browser
rowsetsh                                         # choose a saved connection
rowsetsh --connection "PostgreSQL Lite"           # open a connection directly
rowset connections                               # list saved connections
rowset query --connection NAME --file query.sql   # noninteractive query
rowset start                                     # Core without opening Studio
rowset restart                                   # restart Core
rowset stop                                      # stop Core; roll back open transactions
```

- Core starts on demand and keeps running after you close Studio or shell.
- Prompt: `PostgreSQL Lite [postgres · rowset@rowset_demo]>`; updates when you switch databases.
- In `rowsetsh`: **Enter** runs, **Tab** completes, **Shift+Enter** adds a line; **Alt+Enter** works on older terminals.
- **F1** help · **F4** schema · **F7** history · **F9** saved queries · **Ctrl+T** new tab · **F6** switch tab.
- Use native database commands in shell; use Studio's forms for visual schema changes.

## Develop

```sh
(cd rowset-studio && npm ci)
sh scripts/build-local-binary.sh
(cd rowset-core && go vet ./... && go test ./...)
(cd rowset-studio && npm run lint && npm test)
```

- Output: `dists/local/rowset` and `rowsetsh`.
- Requirements: [Go](rowset-core/go.mod), Node.js/npm; native DuckDB builds also need a C/C++ toolchain.
- [Build, development and extension guide](docs/usage.md#build-from-source).

## License

[PolyForm Noncommercial 1.0.0](LICENSE).
