# Rowset Studio

[Website](https://rowset.dev) · [Download](https://github.com/rowsetdev/rowset-studio/releases) · [Blog](https://rowset.dev/blog)

<table align="center"><tr>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/postgres.png" height="36" alt="PostgreSQL" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/mysql.png" height="36" alt="MySQL" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/mariadb.png" height="36" alt="MariaDB" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/mssql.svg" height="36" alt="SQL Server" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/cockroachdb.svg" height="36" alt="CockroachDB" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/clickhouse.svg" height="36" alt="ClickHouse" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/mongodb.svg" height="36" alt="MongoDB" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/redis.svg" height="36" alt="Redis" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/cassandra.svg" height="36" alt="Cassandra" /></td>
  <td align="center" width="72"><img src="../rowset-studio/src/assets/engines/elasticsearch.svg" height="36" alt="Elasticsearch" /></td>
</tr></table>

<p align="center">
  <b>A local-first SQL &amp; NoSQL workspace — one executable, no server to run, nothing to sign in to.</b>
</p>

<p align="center">
  <a href="https://github.com/rowsetdev/rowset-studio/releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/rowsetdev/rowset-studio?display_name=tag&sort=semver&label=release"></a>
  <a href="../LICENSE"><img alt="License" src="https://img.shields.io/badge/license-PolyForm%20Noncommercial%201.0.0-blue.svg"></a>
  <a href="../rowset-core/go.mod"><img alt="Go" src="https://img.shields.io/github/go-mod/go-version/rowsetdev/rowset-studio?filename=rowset-core%2Fgo.mod"></a>
  <img alt="Platforms" src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey">
</p>

Rowset Studio runs entirely on your own computer. One executable starts a local
server on the loopback address, signs you in with a one-use ticket and opens
the Studio in your browser — no account, no cloud, no separate database to
install for the app itself. Credentials, notebooks and workspaces are
encrypted in a local SQLite database.

## Supported engines

| Engine | Connection | What's supported |
| --- | --- | --- |
| <img src="../rowset-studio/src/assets/engines/postgres.png" height="18" valign="middle"> PostgreSQL | Host/port or URL, SSH tunnel | Full SQL editor, DDL, CSV import, row editing, schema compare |
| <img src="../rowset-studio/src/assets/engines/mysql.png" height="18" valign="middle"> MySQL | Host/port or URL, SSH tunnel | Full SQL editor, DDL, CSV import, row editing, schema compare |
| <img src="../rowset-studio/src/assets/engines/mariadb.png" height="18" valign="middle"> MariaDB | Host/port or URL, SSH tunnel | Full SQL editor, DDL, CSV import, row editing, schema compare |
| <img src="../rowset-studio/src/assets/engines/mssql.svg" height="18" valign="middle"> SQL Server | Host/port or URL, SSH tunnel | SQL editor, DDL, CSV import, row editing, schema compare, estimated and actual plans |
| <img src="../rowset-studio/src/assets/engines/cockroachdb.svg" height="18" valign="middle"> CockroachDB | Host/port (PostgreSQL wire protocol) | SQL editor, transactions, DDL, CSV import/export, row editing, estimated and actual plans |
| SQLite | Absolute path to an existing file | SQL, transactions, schema, keys, indexes, DDL, CSV import/export, JSON export |
| DuckDB | Absolute path to an existing file; DuckDB-enabled build | SQL, transactions, tables/views, DDL, CSV import/export, JSON and Parquet export |
| <img src="../rowset-studio/src/assets/engines/clickhouse.svg" height="18" valign="middle"> ClickHouse | Native TCP: 9440 with TLS, 9000 without | SQL, databases, tables/views, DDL, CSV/JSON export, estimated plans |
| <img src="../rowset-studio/src/assets/engines/mongodb.svg" height="18" valign="middle"> MongoDB | Host/port or a `mongodb+srv://` address (MongoDB Atlas), SSH tunnel; `authSource=admin` | Compass-style filter/project/sort/skip/limit query bar synced with `db.collection.find()`, `db.collection.aggregate([...])` read-only pipelines, document insert/update/delete with row backups, manual-commit transactions (replica set or mongos required), whole-collection JSON/CSV export and a sampled Schema tab (field types and presence) from the schema browser |
| <img src="../rowset-studio/src/assets/engines/redis.svg" height="18" valign="middle"> Redis | Host/port, SSH tunnel | Pattern/type scan bar, keys grouped by type as pseudo-tables, redis-cli data commands in the editor and shell, string/hash key writes and delete with row backups |
| Valkey | Host/port, SSH tunnel | Redis-compatible pattern/type scan bar, key previews, redis-cli data commands, string/hash key writes and delete with row backups |
| <img src="../rowset-studio/src/assets/engines/cassandra.svg" height="18" valign="middle"> Cassandra | Contact points, keyspace, TLS/SSH, consistency/paging | Governed CQL reads/writes/DDL/batches with row backups, schema/DDL, CSV import, CSV/JSON export, CQL `INSERT JSON` export for base tables without counters |
| <img src="../rowset-studio/src/assets/engines/elasticsearch.svg" height="18" valign="middle"> Elasticsearch | HTTP API host/port, SSH tunnel | Index/query/size search bar with `sort`/`search_after` pagination and `aggs`, Kibana Dev Tools requests (`GET /orders/_search`, `_bulk`, `_update`, `_mapping`, `_sql`, `_cat`) in the editor and shell, index mapping browsing (object/nested subfields as `address.city`, multi-fields as `name.keyword`), document index/update/delete with row backups |

MongoDB, Redis, Valkey and Elasticsearch writes are mostly single-document/key
operations (MongoDB adds updateMany/deleteMany; Redis runs data commands on
named keys); MongoDB additionally has read-only
aggregation pipelines and manual-commit transactions (a replica set or
mongos is required — a standalone server rejects the transaction with a
clear error). Cassandra uses governed CQL. Each has a query bar tailored to
it — see [Additional databases](#additional-databases-and-schema-comparison)
below for exact limits.

## Features

- **Connections** — paste a connection URL or fill in the form. TLS modes
  `disable`, `require`, `verify-ca` and `verify-full`, custom CA and client
  certificates. Several nodes per connection with primary/secondary detection
  and routing. Reach a database through an **SSH tunnel** (password or
  private key), with the server's host key trusted the first time and
  verified on every connection. A **Safe mode** switch per connection blocks
  every write statement, no separate read-only role required. On
  PostgreSQL, CockroachDB, MySQL, MariaDB and SQLite the connection also
  opens in the database's own read-only mode, so a function or procedure
  that writes fails there too. **Test connection** in the form tries the
  values before they are saved; **Test all**
  on the Connections page pings every filtered connection at once.
- **Duplicate** opens the form filled in from an existing connection and saves
  it as a new one. Leave the password blank to copy the stored one; secrets are
  copied inside Rowset and not shown. Policies set for the original connection
  are copied too.
- MongoDB Atlas: paste the `mongodb+srv://` URL into the form, or enter
  `mongodb+srv://` and the cluster name as the host. The port is not used, and
  TLS checks each server's own name.
- **Command palette** (<kbd>⇧⌘K</kbd>) — jump to any connection or page
  without leaving the keyboard.
- **SQL editor** — run the statement at the cursor, the selection, or every
  statement in the tab (each keeps its own result). Auto-commit or manual
  commit mode with explicit Commit/Rollback, cancellation, formatting,
  open/download `.sql` files, and a **Snippets** menu to save and reuse
  statements per connection. Its **Server diagnostics** section opens ready
  queries in a tab of their own. PostgreSQL, MySQL, MariaDB, SQL Server and
  ClickHouse: sessions and running queries, blocked and blocking sessions,
  largest tables, dead rows and unused indexes (PostgreSQL), roles or
  accounts with their privileges, and cancel or end a session by id. Also
  the slowest statements (PostgreSQL `pg_stat_statements`, MySQL/MariaDB
  statement digests from performance_schema, SQL Server top queries by CPU,
  ClickHouse's query log), database sizes, PostgreSQL long-running
  transactions and changed settings, MySQL/MariaDB connection and buffer
  pool counters, SQL Server missing index suggestions and wait statistics,
  and ClickHouse merges and disk usage.
  Elasticsearch: cluster health, index sizes, shards,
  running searches and nodes. Redis and Valkey: server info, keys per
  database, memory, slow log, connected clients and latency spikes. They run under the connection's policies;
  cancelling or ending a session is governed as DDL.
- **Execution plans** — Explain draws the plan of a statement as a diagram
  with cost heat and warnings; actual rows and timings on request for
  PostgreSQL, MySQL, MariaDB, SQL Server and CockroachDB. ClickHouse gets a
  text plan only (no actual-rows mode). On MongoDB, Explain draws a find()
  or aggregate() as Compass's Explain Plan does: stages, index used,
  documents and keys examined against returned, and warnings for a
  collection scan, many documents read per result and a sort in memory or
  spilled to disk; actual counts run the query under the same read
  policies.
- **Edit rows** — change cells of a one-table result, review the generated
  UPDATE statements and apply them like any query.
- **CSV import** — import a CSV file into a table in one transaction, with a
  preview and column mapping.
- **Schema browser** — schemas, tables, views, routines, triggers, MySQL and
  MariaDB events, columns and indexes, with quick actions to open a table,
  show an object's definition or copy names.
- **Notebooks** — Markdown notes and SQL cells together, encrypted and saved
  automatically. Export as Markdown or as a SQL script. **Save** in the
  editor adds the current query to a notebook; a cell opens in a new editor
  tab.
- **Row backups** — optionally save the rows/documents/keys an UPDATE,
  DELETE or write changes, for every supported engine (up to 10,000 per
  SQL/Cassandra statement; MongoDB/Redis/Elasticsearch back up one
  document or key at a time); Activity → Row backups restores them in one
  click or opens the restore statements/script in a new tab to review or
  edit first. A backed-up SQL write runs in one transaction with its backup
  and is rolled back if it changed other rows than the backup saved; a
  WHERE that picks rows at random is refused with a backup, and a DELETE
  that foreign keys cascade says which tables' rows the backup lacks. A
  backup restored once asks before it is restored again.
- **Schedules** — run a SELECT at set times in your time zone and save each
  result as a CSV or JSON file, while Rowset Studio is running.
- **Slack notifications** (Account) — paste an incoming webhook address and
  Rowset posts scheduled runs (all, or failures only) and any statement or
  export that took longer than the threshold you set, on every engine. Rows
  are never sent; the first three lines of the statement are.
- **Activity** — your statements across every connection, plus
  per-connection history in the editor.
- **Policies** — default guardrails (block `DELETE`/`UPDATE` without
  `WHERE`, `DROP`, `TRUNCATE`; a `WHERE` that reads no column, such as
  `WHERE 1` or `WHERE 'a' LIKE '%'`, counts as none) plus an optional guardrail for table reads
  without `WHERE`, and your own
  rules: block a table, schema or statement type, limit rows, stop long
  queries, allow writes only in a time window.
- **SQL assistant** — write a statement from your schema, explain or rewrite
  the one in the editor, ask which index would help it, or ask why the last
  run failed. Off until you set it up in Account. See
  [SQL assistant](#sql-assistant) below.
- **Workspace autosave** — tabs survive restarts; concurrent edits from
  another window are detected instead of overwritten. Tabs can be exported
  and imported.

## SQL assistant

The assistant is off until you choose where its answers come from, in
**Account → SQL assistant**:

| Choice | What it uses |
| --- | --- |
| Off | the default; nothing leaves your computer |
| Command on this computer | a `claude` or `codex` command already installed and signed in, so no key is stored in Rowset. Personal workspaces only — on a shared server the command would run on the server, as the server |
| Anthropic API key | your own key, encrypted with the rest of your secrets |
| OpenAI API key | your own key, encrypted with the rest of your secrets |

A key is stored for the provider it belongs to; choosing a different
provider asks for that provider's own key.

From the **Assistant** panel beside the editor you can ask it to write a
statement from a description, explain the statement in the editor, rewrite it
to run faster, suggest an index for it, or explain the error of a run that
failed. A statement it answers with opens in a new tab rather than running:
read it before you run it.

**What is sent.** The statement, the error, the execution plan if you asked
about one, and — unless you turn that off — the table and column names, their
types and the indexes of the open database. The contents of your tables are
never sent. Turn the schema off and the assistant only sees what you type.

## Additional databases and schema comparison

**Schema comparison** is available in the sidebar and a database's menu.
Choose the desired source structure and the target database/schema. The page
compares table/column metadata and index summaries, and shows each table's
DDL side by side. A migration draft opens in the target SQL editor without
running. Only simple nullable column additions are generated; other changes
remain explicit manual steps. This is not a complete dependency-aware
migration tool: CHECK constraints, complete index/FK definitions, views and
routines need separate DDL review. Failed metadata reads are shown and
disable drafts. MongoDB, Redis, Valkey and Elasticsearch have no
table/column metadata to diff, so they don't appear in the connection
pickers.

MongoDB, Redis, Valkey and Elasticsearch support single-document/key
insert, update and delete from the query toolbar's **Write** action, behind
the same policy, read-only and audit rules as SQL writes. MongoDB also runs
read-only `aggregate()` pipelines, with `$out`, `$merge`, `$lookup` and
other writing/cross-collection/JavaScript stages rejected, and manual-commit
transactions (see above; MongoDB-only, requires a replica set or mongos).
All four also take a row backup before an update/delete/overwrite (see Row
backups above): MongoDB backs up the document, Elasticsearch re-indexes it
on restore; Redis/Valkey capture the key with `DUMP`/`PTTL` and restore it
with `RESTORE`, byte-for-byte with its original TTL, or remove it if it
didn't exist before the write (Redis has no distinct update mode, so a
`Write` "Set" is backed up the same as a delete). SSH tunnels are
supported for all four; bulk write APIs are not yet, and
index/primary-key/foreign-key metadata is not loaded for any
non-`database/sql` engine (SQLite, DuckDB, ClickHouse and these four).
Inline grid editing remains available only for the SQL engines, since it's
built on generated UPDATE/DELETE statements.
Cassandra supports CSV import in logged batches, CSV/JSON export, and row
backups on a governed UPDATE/DELETE with a WHERE clause — restricted to
tables using only scalar column types it can round-trip as a CQL literal
(text, the int family, boolean, uuid/timeuuid, timestamp, blob,
float/double, decimal, varint, inet); collections, tuples, UDTs, duration,
date/time-of-day columns and counter tables are skipped, with a reason
shown in the run result. Query each engine's own tools
directly for operations Rowset doesn't cover yet.

Release builds include DuckDB on macOS and Linux (x64 and ARM64) and
Windows x64. The native Windows ARM64 build uses the portable Go build.
Native `build-local-binary.sh` builds for supported DuckDB targets require a
working C/C++ compiler. Studio only offers DuckDB when the server includes it.

A DuckDB connection reaches only the folder its database file sits in:
`read_csv`, `read_parquet`, `COPY` and `ATTACH` work on files in that folder
and are refused elsewhere, extensions cannot be installed, and the setting is
locked so a query cannot lift it. Put the files you want to query next to the
database file.

In a local workspace, open **Connections → Analyze a file** and choose a
CSV, JSON, NDJSON or Parquet file up to 256 MiB. Rowset saves a DuckDB
connection with a `data` table. Open that connection in Studio or with
`rowsetsh`. The Parquet button in the result grid reruns the SELECT
through the connection's policies and downloads the resulting file.

```sh
rowset dataset --name sales sales.csv
rowsetsh --connection sales
rowset query --connection sales --sql "SELECT * FROM data" --format parquet --output sales.parquet
```

Dataset files live alongside the Rowset data in `datasets/`. Keep that
directory when backing up the workspace. Removing a connection leaves
its database file on disk.

## Query results and parameters

Each column header shows the column's data type, a **PK** mark on primary keys
and an **FK** mark on foreign keys. Click a foreign key value to open the row
it points at in a new tab; the read runs under the same policies as any
query. PostgreSQL, CockroachDB, MySQL, MariaDB and SQL Server report where a
column comes from for any query. For SQLite and DuckDB the marks appear on a
plain `SELECT * FROM one_table`. Columns are as wide as what they hold; drag a
header's edge to change that.

PostGIS shapes read as text with their spatial reference, such as
`SRID=4326;POINT(29 41)`, and the header shows the declared shape and SRID.
A shape over 8 KB shows its first part and how many points it has; such a
value cannot be edited or copied as an INSERT. Exports keep every value as
stored (hex EWKB). MySQL and SQL Server spatial values are shown as hex.

The result toolbar filters already loaded rows without querying the
database. Add conditions for a column or search all columns; conditions
combine with AND. Numeric comparisons preserve decimal and integer
precision. Grid, text and CSV/JSON exports use the filtered rows; edits
retain their original row identity.

### Charts

**Chart** in the result toolbar draws the result. Studio picks a chart from
the columns (a date and numbers make a line, a category and numbers make
bars, two numbers make a scatter, one number makes a histogram); **Auto**
picks again. The type strip offers bar, line, area, scatter, bubble, pie,
donut, histogram, box plot, heatmap, stock (open/high/low/close) and range
area. **Settings** choose the X axis, measures with their aggregate (sum,
average, min, max, median, count, count distinct), a per-series type and
left/right axis, a split column, the time bucket (automatic, minute to
year), sort, top N with the rest folded into Other, stacking (stacked or
to 100%), horizontal bars, smooth lines, data labels, log scale, legend,
zoom and a title. **Split** shows the grid beside the chart, and grid
filters redraw it. **Export** saves a PNG (2×), an SVG, the chart's data as
CSV, or copies the image.

**Data** chooses what the chart counts. *Loaded rows* are the rows in the
grid. *Full result in <engine>* wraps the statement in a `GROUP BY` and runs
it through the connection's policies like any query, so a result the row
limit cut short is charted in full; **Show SQL** shows the query. It is the
default for a cut-short result on DuckDB, PostgreSQL, CockroachDB, SQLite,
MySQL, MariaDB, SQL Server and ClickHouse, and needs a single SELECT outside
a transaction with no grid filters. MongoDB and Elasticsearch documents
chart by their fields (nested ones as `address.city`); an `aggregate()`
pipeline or an aggregation is how they chart all their data. Other
engines, and chart types that
plot single rows (scatter, bubble, histogram, box plot, stock, range area), use the loaded
rows. Each query's chart is remembered in this browser.

SQL queries can use `{{name}}` value placeholders outside strings and
comments. The editor shows a parameter field for each name, with Text,
Number, Boolean and NULL types. Values live only in the current session.
Rowset expands typed SQL literals before sending a query through the normal
policies and execution path; this is not server-side prepared-statement
binding. Executed values appear in history. All script parameters are
checked before the first statement runs. Parameterized schedules and
multi-connection runs are not supported yet.

For MongoDB, select the connection in the same editor and open a collection
from the explorer. A Compass-style bar (Filter / Project / Sort / Skip /
Limit / Max Time MS) stays in sync with the raw
`{ "collection": "items", "filter": {}, "sort": {}, "limit": 100 }`
Extended JSON below it — editing either one updates the other. Run, Stop,
saved tabs, history and results use the common workspace. Formatting and
request construction preserve raw numeric literals; result documents retain
BSON type information.

## Install

**macOS and Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/rowsetdev/rowset-studio/main/install.sh | sh
```

**Windows** (PowerShell)

```powershell
irm https://raw.githubusercontent.com/rowsetdev/rowset-studio/main/install.ps1 | iex
```

The installer downloads the latest release, verifies its SHA-256 checksum and
installs for the current user only; no administrator rights are needed.
On macOS and Linux, it opens Studio in your default browser after installation.
Set `ROWSET_DESKTOP_NO_BROWSER=1` in unattended installs to skip opening Studio.

| System | Installed to |
| --- | --- |
| macOS | `~/Applications/Rowset Studio.app` and `rowset` / `rowsetsh` in `~/.local/bin` |
| Linux | `rowset` / `rowsetsh` in `~/.local/bin` and an applications-menu entry |
| Windows | `rowset` / `rowsetsh` on the user `PATH` and a Studio Start menu entry |

**Homebrew** (macOS and Linux)

```sh
brew install rowsetdev/tap/rowset
rowset open
```

The [rowsetdev/tap](https://github.com/rowsetdev/homebrew-tap) formula installs
the `rowset` and `rowsetsh` commands from the same release archives, checked
against the release's SHA256SUMS; the release workflow updates the tap as
soon as a release is published. Update with `brew upgrade rowset` and remove with `brew uninstall
rowset`; your connections, notebooks and keys stay in the data directory. The
formula installs the commands only, not `Rowset Studio.app`. Use one install
method at a time: the installer's `~/.local/bin/rowset` and Homebrew's
`rowset` are separate copies, and whichever comes first on your `PATH` runs.
On Linux without a recent system GCC, Homebrew may install its own GCC the
first time.

Run the same command again to update. `ROWSET_VERSION=0.0.13` installs a
specific release. To uninstall, run `sh -s -- --uninstall` instead of `sh` on
macOS/Linux, or set `$env:ROWSET_UNINSTALL = 1` before the PowerShell
command; your connections and notebooks are kept.

Prefer to download yourself? Every
[release](https://github.com/rowsetdev/rowset-studio/releases) has archives
for macOS (Apple silicon, Intel and a universal app), Windows and Linux (x64
and ARM64) plus `SHA256SUMS`. Releases are not code-signed yet, so a file
downloaded with a browser triggers Gatekeeper or SmartScreen; on macOS,
`xattr -dr com.apple.quarantine "Rowset Studio.app"` clears it.

## Run

Open **Rowset Studio** from the applications menu, or run `rowset open`.
Rowset starts the local Core service on first use, prints its loopback
address and opens Studio in your default browser. The application shortcuts
use the same personal workspace. Core keeps running after you close the
browser or terminal.

| Command | Effect |
| --- | --- |
| `rowset` or `rowset open` | open Studio in the default browser |
| `rowsetsh` | select a saved connection and run queries interactively |
| `rowset connections` | list saved connections |
| `rowset query --connection NAME --file query.sql` | run a query from a file, `--sql` or stdin |
| `rowset start` | start Core without opening Studio |
| `rowset stop` | stop Core and roll back open transactions |
| `rowset restart` | restart Core without opening Studio |
| `rowset --version` | print the version |

A script of several statements runs the way Studio's Run all does: statement
by statement (on SQL Server, batch by batch between `GO` lines; on Cassandra a
BEGIN BATCH … APPLY BATCH stays one statement), stopping at
the first one that fails. Every result is printed, including each result of
a batch that returns several; `--format json` puts the results after the first
in `more`. The results of the statements before a failure are printed before
the error.

**Shutdown Rowset** at the bottom of the sidebar stops the server. On macOS
the menu-bar icon also offers **Open Rowset** and **Quit**; quitting asks to
roll back open transactions. The icon belongs to Rowset Studio.app: it appears
when the app is opened or its `rowset open` or `rowset start` runs, and leaves
when Rowset stops. A Homebrew installation has no app and no icon.

### Terminal workspace

Run `rowsetsh` to choose a saved connection, or `rowsetsh --connection NAME`
to open it directly. Rowset automatically saves the shell's open tabs, active
tab, connections, databases and query drafts in its encrypted local workspace.
They reopen with `rowsetsh`. Executed queries remain in Rowset's query history.
Enter runs the query and returns to a fresh prompt. Unclosed quotes or
parentheses continue on the next line. Shift+Enter adds a line on terminals
with extended keyboard support, including Ghostty. Alt+Enter also adds a line.
The header shows the connection and engine; the prompt shows the connection, engine, configured database user and current database. Each tab keeps a
scrollable transcript, and queries can run while you work in another tab.
Readable engine badges identify the active connection; production connections keep
their red color and a ▲ marker. The footer checks the active saved connection
every 30 seconds and shows checking, online (with latency and check time), or
unreachable. A query syntax error does not by itself mark a connection offline.
Use `\status` to check immediately and see failure details. This tests the
saved connection's configured database, rather than a database selected with `USE`.

Open `\help` or press F1 for commands, shortcuts and engine-specific examples.
Esc returns to the previous screen; F1 preserves an unfinished query draft.
The input cursor blinks on a blank cell. Enter on an empty prompt advances to a new prompt without sending a query. Use `clear` or `\clear` to clear the
current tab's output, or Ctrl+L to clear it while preserving an unfinished draft.
Clearing output preserves query history, the last exportable result and running queries.
To save the current tab's last successful result without running its query again:

```text
\export results.csv
\export "~/Downloads/query result.json"
\export result.txt
```

CSV keeps the column header, JSON contains columns, rows and result metadata,
and TXT uses the shell's bordered table. Exports include only fetched rows,
including any row limit; a truncated result is identified in the confirmation.
Existing files are never overwritten. Results stay in memory for the current
shell session; restored drafts need to be run before they can be exported.

| Shortcut | Action |
| --- | --- |
| F1 / `\help` | Open help; Esc returns to the previous screen |
| Ctrl+L / `clear` / `\clear` | Clear the active tab's output |
| Enter / Shift+Enter | Run the query / add a line (Alt+Enter also works) |
| Ctrl+T | Open another tab, including a second tab for the same connection |
| Ctrl+G | Find a connection and switch to its tab, or open it if needed |
| F6 / Alt+← / Alt+→ | Switch tabs |
| Ctrl+B | Leave the current tab running and switch to another tab |
| F4 | Browse the current connection's databases, schemas, tables, views and columns |
| F7 | Search the saved history for the current connection |
| F8 | Cancel the active tab's query |
| Ctrl+O | Move focus between the editor and results |
| PgUp / PgDn | Scroll results vertically |
| Alt+↑ / Alt+↓ | Recall recent queries from the current connection |
| Tab | Complete a SQL or CQL keyword, table or column name |
| Ctrl+W / Ctrl+Q | Close the current tab / quit the shell |

In history, type part of a query to search, and use Ctrl+G to choose a
different saved connection. Select a match and press Enter to load it
into the editor. If the current tab has a different draft or connection,
Rowset opens the query in a new tab.

In the schema browser, use ↑/↓ and Enter to open an item, Backspace to go
up, and Esc to return to the query. Ctrl+D opens a query tab on the database
you are browsing. Ctrl+U refreshes the catalog.

Completion uses the selected tab's database. Try Tab after `FROM ord`,
`analytics.` or `o.` when `o` is a table alias. A dot also opens matching
suggestions. Use ↑/↓ to choose a suggestion and Tab to insert it.

The shell runs SQL on PostgreSQL, MySQL, MariaDB, SQL Server, CockroachDB,
SQLite, DuckDB and ClickHouse. Cassandra uses CQL. MongoDB accepts db.collection method calls, Redis and Valkey accept
redis-cli data commands such as HGETALL, LPUSH, ZRANGE and TTL, and Elasticsearch uses JSON searches. DuckDB requires a DuckDB-enabled build.
All clients use the same saved connections and Core query policies.

Studio also provides the schema explorer, visual result grid, manual
transactions on supported engines, document and key editing, notebooks,
and scheduled queries. For scripting, use `rowset query --format json`
or `--format csv`.

The result grid shows NULL as a badge and an empty text as *empty*, puts numbers
on the right, shows booleans as ✓ and ✗, and gives dates one form. Hover a date
for its time zone and how long ago it was. **View** in the
result toolbar holds the grid settings: the row density (Compact, Default or
Roomy) and the thousand separator, which sets numbers of five or more digits in
groups of three, except in key columns. Rowset stores them in its local database
per user, so another browser shows the same grid.
Click a JSON value to open it as a tree. Only the display changes: copying cells,
the Copy menu and exports use the stored value.

In the Explorer, **+** adds a connection, and the ⋯ menu of a connection edits,
duplicates or deletes it, over the editor. The Connections page lists them all.

The result grid's Copy menu copies the rows shown (with its filters and
sort) as TSV, which pastes into Excel, Numbers or Google Sheets as cells, as
a Markdown table, CSV or JSON, and on SQL engines as INSERT statements into
the result's table (or `my_table` to rename when the result joins tables).

Data lives in `Rowset/Community` under the user configuration directory
(`~/Library/Application Support` on macOS, `%AppData%` on Windows,
`~/.config` on Linux). Set `ROWSET_DESKTOP_DIR` to use another directory, for
example a disposable test workspace. Exported workspace JSON is **not**
encrypted.

The encryption key for stored passwords and SSH keys, and the sign-in token
secret, are kept in the system keychain (macOS Keychain, Windows Credential
Manager, Secret Service on Linux) under the service `Rowset`;
`rowset-community.env` holds only the entry's id (`ROWSET_KEYCHAIN_ID`). A
copy of the data directory is therefore useless without the keychain of the
computer that made it, and Rowset refuses to start on such a copy rather than
create new keys. An installation from before 0.1.17 moves its keys there on
the first start. Where no keychain is reachable (a Linux server without a
secret service) the keys stay in `rowset-community.env`; then the directory
holds the keys and must not be shared. Start Rowset once with
`ROWSET_SECRET_STORE=file` to move the keys back into the file, for example
before moving the directory to another computer or going back to an older
version.

To measure memory or CPU while reproducing a problem, start Rowset with
`ROWSET_PPROF_ADDR=127.0.0.1:6060` and read
`http://127.0.0.1:6060/debug/pprof/` (for example `go tool pprof
http://127.0.0.1:6060/debug/pprof/heap`). Only a loopback address is accepted;
the profiler is off unless the variable is set.

Rowset writes a copy of its database into `snapshots/` in the same directory
once a day and keeps the newest seven. Before a new version upgrades the
database it also writes a `before-…` copy and keeps the newest ten. To go
back to a copy, quit Rowset and put the file in place of
`rowset-community.sqlite3`.

Statement history and the audit log are kept for as long as you keep them.
A statement costs about 4 KB across the two and their indexes, so a few
hundred statements a day come to roughly half a gigabyte over a year, and a
personal workspace never removes any of it on its own. To remove old entries
automatically, set a period in days:

| Variable | Removes |
| --- | --- |
| `ROWSET_QUERY_HISTORY_RETENTION_DAYS` | history entries older than this |
| `ROWSET_AUDIT_RETENTION_DAYS` | audit entries older than this |

A shared server applies 30 days of history and 90 days of audit unless these
are set; `0` keeps everything. When a period removes enough to be worth it,
the file is rewritten so the space goes back to the disk.

## Build from source

```sh
sh scripts/build-local-binary.sh                             # this computer
GOOS=windows GOARCH=amd64 sh scripts/build-local-binary.sh   # Windows, rowset.exe
sh scripts/package-macos.sh                                  # macOS menu-bar app
sh scripts/release-build.sh 0.0.13 release                   # every release asset
```

Pushing a `vX.Y.Z` tag that matches `rowset-studio/package.json` runs the
release workflow, which tests, builds and publishes the assets.

## Build requirements

- Go 1.26.12 or later
- Node.js with npm (install Studio dependencies with `npm ci` in
  `rowset-studio`)
- For the macOS app: Xcode command-line tools (`swiftc`, `codesign`)

## Development

| Directory | Contents |
| --- | --- |
| `rowset-core` | Go server: API, database engines, local store |
| `rowset-core/sqlguard` | SQL classification and rewriting used by policies |
| `rowset-studio` | React/TypeScript Studio (Vite, TanStack Query, Monaco) |
| `deploy/desktop` | macOS menu-bar wrapper |

Another front-end project can embed Studio: install `@rowsetdev/studio` from
this repository and call `mountStudio(root)`.

```sh
(cd rowset-core && go vet ./... && go test ./...)
(cd rowset-studio && npm run build && npm run lint && npm test)
GOCACHE=/tmp/rowset-build-cache sh scripts/build-local-binary.sh
(cd rowset-studio && npm run test:e2e) # local Chrome + sqlite3 required
(cd rowset-studio && npm run test:e2e:postgres) # local Chrome + Docker required
node --experimental-strip-types rowset-studio/scripts/bench-grid.mjs
```

Live engine tests run against real database servers and are skipped unless
their credentials are set:

`python3 scripts/audit/run.py all` runs each engine's container and
file-engine probes one at a time from the repository root, to record which
operations are verified live and which remain unverified. Image digests
are locked in `scripts/audit/images.lock.json`; JSON evidence is written
under `reports/audit-evidence/`.

| Engine | Variables |
| --- | --- |
| PostgreSQL / MySQL / MariaDB / SQL Server | `ROWSET_MATRIX_POSTGRES_PASSWORD`, `ROWSET_MATRIX_MYSQL_PASSWORD`, `ROWSET_MATRIX_MARIADB_PASSWORD`, `ROWSET_MATRIX_MSSQL_PASSWORD` |
| CockroachDB | `ROWSET_TEST_COCKROACHDB_HOST` (+ `_PORT`) |
| PostGIS | `ROWSET_TEST_POSTGIS_ADDR` (host:port), `ROWSET_TEST_POSTGIS_PASSWORD` |
| Redis | `ROWSET_TEST_REDIS_HOST` (+ `_PORT`) |
| Cassandra | `ROWSET_TEST_CASSANDRA_HOST` (+ `_PORT`) |
| Elasticsearch | `ROWSET_TEST_ELASTICSEARCH_HOST` (+ `_PORT`) |
| ClickHouse | `ROWSET_TEST_CLICKHOUSE_HOST`, optional `ROWSET_TEST_CLICKHOUSE_PASSWORD`, `ROWSET_MATRIX_CLICKHOUSE_PORT` |
| MongoDB | `ROWSET_TEST_MONGODB_HOST`, optional `ROWSET_MATRIX_MONGODB_PORT` |

CI runs isolated live-engine jobs for these engines alongside the self-contained
Go and Studio suites. The SQL live jobs check that each selected engine's plan
and transaction subtests actually pass, so a skipped integration test cannot
be mistaken for coverage.

The version lives in `rowset-studio/package.json`; the build scripts stamp
it into Studio, the executable and the macOS app. See
[CHANGELOG.md](../CHANGELOG.md).

## License

Rowset Studio is source-available under the
[PolyForm Noncommercial License 1.0.0](../LICENSE): the source is open to read,
fork and modify, and free to use for any noncommercial purpose, but not for
commercial use. For a commercial license, get in touch.

### Inspecting and managing database objects

In Studio, open a table's **More actions → Inspect structure…** menu. The
inspector brings columns, nullability, primary keys, defaults, generated
values, comments, outgoing/incoming references, indexes and DDL together.
Index names are also visible in the explorer. Besides tables, views and
indexes, the explorer lists materialized views, procedures and functions with
their parameters, events, sequences, triggers, types (enum, domain, composite,
alias), PostgreSQL extensions, SQL Server synonyms and DuckDB macros. **Call
script** on a routine opens a tab with the call written out, NULL in place of
each argument; nothing runs until you run it. The inspector includes primary
indexes, key order, included columns and predicates when the database reports them.
**Refresh metadata** bypasses the schema cache without changing the query draft.

On writable PostgreSQL, MySQL/MariaDB, SQL Server, SQLite, DuckDB and CockroachDB
connections, **Create index SQL…** builds a single or composite index with
ordered columns, ASC/DESC and optional uniqueness. **Preview DROP INDEX SQL…**
uses the engine's own syntax. Both open a new editor tab; Run still goes through
Core's normal permissions and policies. Primary indexes and SQLite automatic
constraint indexes do not offer a DROP script. A database may also reject a
DROP for an index that belongs to a constraint; inspect its DDL in that case.
The default `deny_drop` policy also applies to generated DROP scripts.

Maintenance script on a table (PostgreSQL, MySQL, MariaDB, SQL Server,
SQLite, ClickHouse) opens a new tab with the usual maintenance statement live
and heavier ones commented out, as pgAdmin's Maintenance dialog and
Workbench's Table Maintenance offer them: `VACUUM (ANALYZE, VERBOSE)` with
ANALYZE, REINDEX and VACUUM FULL; `ANALYZE TABLE` with CHECK and OPTIMIZE;
`UPDATE STATISTICS … WITH FULLSCAN` with index REORGANIZE/REBUILD and DBCC
CHECKTABLE; SQLite ANALYZE/REINDEX/VACUUM; ClickHouse `OPTIMIZE TABLE … FINAL`.
Nothing runs until you press Run, and every statement is DDL for policies.

Table statistics on a table (PostgreSQL, MySQL, MariaDB, SQL Server,
ClickHouse) opens two read-only SELECTs, like pgAdmin's Statistics tab and
SSMS's Disk Usage report; Run all shows both results. The first gives size,
row counts or estimates, scans and, on PostgreSQL, dead rows and the last
VACUUM/ANALYZE; the second lists each index with its usage (scans; MySQL
reads/writes from performance_schema, empty when that is off; SQL Server
seeks/scans/lookups since restart, which needs VIEW DATABASE STATE) and
size. ClickHouse shows active parts and compression per column.

MongoDB collections show indexes and their original options on demand, including
compound keys, uniqueness, TTL, sparse/hidden settings and partial filters,
with each index's usage since the server started and its size on disk
(`$indexStats` and `$collStats`; a user without the indexStats privilege sees
the definitions only).
Opening the explorer does not scan indexes for every collection. Index script
generation is currently for the SQL engines above; MongoDB inspection is read-only.
Inspect structure on a collection also has a Schema tab: Core samples up to
1,000 random documents and lists each field path with its types and the share
of sampled documents that hold it (Compass's Schema view). The sample is a
read, so read policies apply and `limit_rows` caps its size.

In the shell:

```text
\d sales.orders
\indexes sales.orders
\di
\ddl sales.orders
db.orders.getIndexes()
db.getCollection('order-items').getIndexes()
```

Names containing spaces or dots can be quoted, such as `\d "sales.area"."order.items"`.
An unqualified name matching several schemas asks for a qualified name instead
of choosing one. `\d` without a table lists objects; `\di` without a table lists
indexes in the selected database. In F4, select a table and press Tab to switch
between columns and indexes; Ctrl+U refreshes the object in place. Index metadata
and DDL results can also be saved with `\export`.

The product direction is a shared Core metadata model with two clients:
native commands in rowsetsh and compact object panels in Studio. The interaction
research used [DBeaver's index properties](https://dbeaver.com/docs/dbeaver/Creating-Indexes/),
[DataGrip's index SQL preview](https://www.jetbrains.com/help/datagrip/indexes.html)
and [pgcli's native metadata commands](https://www.pgcli.com/commands).
The next management layers should build on this foundation: PostgreSQL/MySQL
sessions and locks, followed by role/grant inspection and engine-specific maintenance.
Schema compare, query plans and saved queries already exist and should feed these flows.

### SQL input and table management

SQL input highlights keywords, strings, numbers, quoted identifiers and comments.
MongoDB input also colors native methods, strings and numbers. Color is presentation only: submitted SQL, cursor positions and saved drafts are unchanged;
`NO_COLOR` is respected. Suggestions appear after a short typing pause. `FROM`/`JOIN`
positions suggest relations, aliases scope columns, and prefix matches rank ahead of
fuzzy matches. Strings and comments do not open suggestions. MongoDB suggests collections after `db.`,
supported native methods after a collection, cursor methods after `find()`, and `_id`
plus fields returned by your queries inside filter objects. No documents are sampled
in the background for completion. Non-identifier collection/field names are quoted;
write methods are omitted on read-only connections. **Tab** inserts the selected
suggestion; **Enter** runs the query. Metadata refreshes after successful DDL.

Studio's database menu offers **Create table SQL…**. **Inspect structure… → Columns**
offers add/rename/drop column and rename/drop table scripts. Studio uses Core's
authenticated `/connections/{id}/schema/script` generator. It prepares SQL without
connecting to the database; normal query execution checks permissions and policies.

In rowsetsh, use the database's native SQL directly:

```sql
CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT);
ALTER TABLE items ADD COLUMN note TEXT;
ALTER TABLE items RENAME COLUMN note TO memo;
```

Enter runs the statement in the current connection and database. Successful DDL
refreshes metadata for the explorer and autocomplete. Visual SQL builders belong
to Studio; shell input keeps the database's established syntax.

Scripts support PostgreSQL, MySQL 8+, current MariaDB, SQL Server, CockroachDB,
SQLite and DuckDB. Forms support portable types, sizes, literal defaults,
CURRENT_DATE/CURRENT_TIMESTAMP and primary keys on new tables. Read-only connections
hide/reject management controls. Changing existing column types/nullability, automatic
SQLite table rebuilds, dependency rewrites and MongoDB collection management are not
included. Existing rows and constraints may require additional SQL. DuckDB adds nullable columns; SQLite ADD COLUMN cannot use a time-expression default. Unsupported forms show an error before preparing a script. `deny_drop` also
covers `ALTER … DROP COLUMN/CONSTRAINT/DEFAULT`; previews do not bypass it.

### Native commands in rowsetsh

MongoDB defaults to mongosh-style BSON documents and acknowledgement objects,
not SQL tables. `find()` / aggregation show arrays; `findOne()` shows one document
or `null`. ObjectId, dates, Long and Decimal128 values keep their type notation.
`--format json` and CSV remain explicit machine-readable formats.

See [mongosh data types](https://www.mongodb.com/docs/mongodb-shell/reference/data-types/).


MongoDB accepts shell calls such as:

```javascript
show dbs
use rowset_demo
show collections
db.orders.find({status: 'paid'}).sort({total: -1}).limit(10)
db.orders.findOne({_id: 101})
db.orders.aggregate([{$match: {status: 'paid'}}])
db.orders.updateOne({_id: 102}, {$set: {status: 'paid'}})
db.orders.updateMany({status: 'new'}, {$set: {status: 'open'}})
db.orders.countDocuments({status: 'paid'})
db.orders.distinct('status')
```

Use `db.getCollection('order-items')` for collection names containing punctuation.
ObjectId, ISODate, NumberLong, NumberInt and NumberDecimal literals are
translated to BSON through Core. Reads are find, findOne, aggregate,
countDocuments, estimatedDocumentCount, distinct and getIndexes; writes are
insertOne, insertMany, updateOne, updateMany, deleteOne and deleteMany.
updateMany and deleteMany need a filter, like UPDATE and DELETE need a WHERE,
and with row backups on they back up every document they change (up to
10,000). Studio's editor runs the same calls except getIndexes (use Inspect
structure): find, findOne, aggregate, countDocuments, estimatedDocumentCount,
distinct, insertOne, insertMany, updateOne/Many and deleteOne/Many, with
JSON arguments (double-quoted field names). insertMany runs outside a
manual-commit transaction.
Indexes and collections are DDL, in the shell and in Studio's editor:
`createIndex({"email": 1}, {"unique": true})` (options: name, unique, sparse,
hidden, expireAfterSeconds, partialFilterExpression), `dropIndex("email_1")`,
`drop()` and `db.createCollection("logs")`. dropIndex and drop are DROPs,
refused while "no DROP" is on; the `_id` index is never dropped.
Unsupported methods report an error.
MongoDB shell calls use the same Core permissions and query policies.

PostgreSQL accepts `\l` and `\dt`, MySQL accepts `SHOW DATABASES`,
`SHOW TABLES` and `USE database`, and SQLite accepts `.databases`
and `.tables`.

Redis and Valkey run data commands as redis-cli does, in the shell and in
Studio's editor (a source starting with `{` is the key browser's JSON scan):
strings, hashes, lists, sets, sorted sets, streams, TTLs, `SCAN`, `DBSIZE`
and `INFO`. Reads count as reads; a write names its key and, with row
backups on, a single-key write or `DEL` is backed up first; `FLUSHDB` and
`FLUSHALL` are deletes without a WHERE, refused unless that policy is off.
The read-only diagnostics run too, as reads: `SLOWLOG GET|LEN`,
`MEMORY USAGE|STATS|DOCTOR`, `CLIENT LIST|INFO` and `LATENCY
LATEST|DOCTOR|HISTORY`, also in Studio's Server diagnostics. Administration
and scripting commands (`CONFIG`, which can return the password, `ACL`,
`CLIENT KILL`, `SLOWLOG RESET`, `EVAL`, `SHUTDOWN`), blocking reads and
pub/sub are not run. `KEYS pattern` and
`SCAN 0 MATCH pattern` list keys as a table, and `SELECT database` switches
the database.

Elasticsearch runs Kibana Dev Tools requests, in the shell and in Studio's
editor (a source starting with `{` is the search bar's JSON search): the
method and path on the first line, the body after it, JSON or NDJSON for
`_bulk` and `_msearch`. Searches show their hits as rows of `_id` and fields,
`_cat` its text, anything else the JSON answer. GET and the read endpoints
(`_search`, `_count`, `_mget`, `_sql`, `_field_caps`, …) are reads, and a
search's `size` is lowered to the row limit. A request on one document
(`/index/_doc/id`, `/index/_update/id`) is an update or delete that row
backups cover; `_delete_by_query` and `_update_by_query` without a query, or
with `match_all`, are writes without a WHERE; creating an index, mappings,
settings and aliases are DDL, and deleting an index is a DROP. Cluster
administration (`_cluster/settings`, `_snapshot`, `_security`, `_nodes`, …)
is not run.

### Lite demo

With Docker Compose installed, run from the repository:

```sh
sh scripts/demo-lite.sh start
rowsetsh
```

The demo starts PostgreSQL and MongoDB on loopback ports 55432 and 57017,
creates an example SQLite file, and registers three Lite connections.
Each includes a saved “Paid orders” query, accessible with F9.
The database containers keep their data in Docker volumes.
Use `sh scripts/demo-lite.sh stop` to stop them.

For a SQLite-only demo, run `sh scripts/demo-lite.sh sqlite`.
