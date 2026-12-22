# Validation, 21–22 December 2026

This run is not a guarantee that every possible feature/database combination is
free of defects. The results below describe the scope of the tests that ran.
Existing live/file tests passed on 12 of 13 engines; SQL Server could not be
validated live because of an environment blocker. That count does not mean every
GUI/shell feature was tested end to end on every engine.
Which features each engine offers is bounded by `internal/engine/capabilities.go`
and the [feature inventory](features.md); for example, SQL transactions or an ER
diagram are not expected on Redis.

## Common checks

- Go: 367 named tests/subtests passed; 78 tests/subtests were skipped because of
  environment conditions. `go vet ./...` passed. These counts belong to the general
  run without live connections; live engine results are listed separately below.
- Go race: the app, api, engine, store, policy and sqlguard packages passed.
- Studio: 134 tests, ESLint, TypeScript and the production build passed.
- Dependencies: the initial React Router and development tooling advisories were
  resolved by updates; the final `npm audit` reports 0 open issues across all
  dependencies.
- A local macOS 0.1.15 binary was built. Windows amd64 and Linux amd64 builds with
  CGO disabled passed; the app was not run on those platforms.
- Raw evidence (test JSON, run logs) is kept by the maintainer outside the
  repository. `scripts/audit/run.py` writes new evidence to the git-ignored
  `reports/` directory.

## Live engines

| Engine | Result | Scope actually checked |
| --- | --- | --- |
| PostgreSQL | Passed | Data types, 100k-row streaming, 300 queries, 1,000 logical clients, schema/index/DDL, plan, CSV import/export, row backup/restore, transaction error/cancel/disconnect, multi-connection run, SSH through the API |
| MySQL | Passed | Data types, large streaming, 300 queries, 1,000 logical clients, schema/DDL/plan, import/export, backup/restore, transactions and multi-connection run |
| MariaDB | Passed | Data types, schema/DDL/plan, import/export, backup/restore, transactions, multi-connection run; the 300-query and 1,000-client tests have no separate MariaDB case |
| SQL Server | Environment blocker | The container did not start on ARM (x86/QEMU address mapping error); live tests did not run. The parser and the Studio batch test with controlled API responses passed |
| CockroachDB | Passed | Connection, database/schema discovery, queries and transaction commit/rollback |
| ClickHouse | Passed on second attempt | Connection, database/schema discovery, queries and large number/decimal values; the first attempt hit EOF while the service was still starting, and passed after a query-readiness check was added |
| MongoDB | Passed | Connection/schema, document query/write, read-only index details, update/delete backup and restore; API commit/rollback on a separate single-member replica set |
| Redis | Passed | The existing live protocol/command test for Redis |
| Valkey | Passed | Redis protocol compatibility test against a Valkey server; not a separate full Studio/shell E2E matrix |
| Cassandra | Passed | Existing live CQL, metadata, write/query and batch test |
| Elasticsearch | Passed after an environment fix | Ping, document write, index mapping/schema and search. The first write attempts could not allocate shards because Docker disk usage was above the 95% watermark; they passed after disk space was freed |
| SQLite | Passed | Query, schema, DDL and rollback on a real file; general API and desktop tests |
| DuckDB | Passed | Query, schema, DDL and numeric precision with the native CGO driver; general API/file-dataset tests |

Live SQL tests ran in separate, disposable containers on shifted ports.
Existing local demo databases were not used as test targets.
The engine JSON reports contain both passed and skipped subtests; a passing parent
test does not mean a skipped engine beneath it was validated.

## Real browser checks

- SQLite/desktop: local sign-in, connection, query, rollback and tabs passed.
  SQLite grid editing is disabled, as expected, when column origin information is
  unavailable.
- PostgreSQL: grid edit, recovery after cancel, reconnect, index and table/column
  SQL drafts, read-only mode, explorer search, and no metadata requests to an
  unopened connection passed.
- MySQL: prefix/DESC index details, lazy cross-database autocomplete, object
  search, table/column lifecycle and policy-controlled DROP passed.
- Idle CPU: with a result on screen, JavaScript time over five seconds was 0.0%.
- Data comparison with controlled API responses: delayed responses, overlapping
  reads, target/key/limit/swap changes, leaving the page, a valid request for the
  200k-row option, and the policy truncation warning passed.
- SQL Server with controlled API responses: Run, Run all, GO separation, several
  SELECTs in one batch, every result tab/value, the batch counter and stopping at
  the first error passed. This does not replace validation against a live SQL
  Server driver.

## Found and fixed

- Stale comparison responses appearing under a new target.
- Unneeded SQL draft generation and repeated comparison scans.
- SQL Server comparison queries using LIMIT instead of TOP.
- Extra result sets of GO-separated batches being lost during Run all.
- 50k/200k-row comparisons exceeding the API's maxRows range, and data truncated
  by a policy looking like a complete comparison.
- The shell counting long output on every redraw, commands bypassing the
  scrollback limit, and trimmed text retaining the old large allocation.
- Live tests risking connections to existing demo databases through fixed ports,
  and an insufficient readiness check for ClickHouse.
- The audit runner gained an x86_64 preflight for SQL Server, cluster/disk
  readiness checks for Elasticsearch, command timeouts, and server logs kept for
  failed tests.

## Open validation gaps

- SQL Server needs a working x86_64 test environment.
- Closed after this report: the shell and `rowset query` split T-SQL scripts at
  `GO` lines and print every result set of a batch (0.1.17).
- TLS/mTLS was not validated live on all engines; the related general tests were
  skipped for lack of a certificate environment. The PostgreSQL SSH API check
  passed live.
- Not every combination of primary/replica topologies was tried live.
- No external-service validation was done for a real AI provider, Slack, or every
  scheduled-export/engine combination; the existing local/mocked tests do not
  mean every external service works.
- Separate browser E2E coverage for MariaDB and the other engines is not as broad
  as for PostgreSQL/MySQL; not every GUI/shell operation was tried live on every
  engine.
- Equivalence of SQL Server `GO N` repetition with sqlcmd is not among the
  features this report validates.

Until these gaps are closed, do not claim that "every feature is validated on
every engine".
