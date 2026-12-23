import test from 'node:test';
import assert from 'node:assert/strict';
import { aggregatedConfig, aggregateQuery, chartDialect, quoteIdentifier, timeSpanQuery, wrappableQuery } from './chartSql.ts';
import { defaultConfig } from './chartData.ts';

const config = (overrides) => ({ ...defaultConfig(), ...overrides });
const byRegion = config({ type: 'bar', x: 'region', series: [{ column: 'revenue', agg: 'sum' }, { column: '', agg: 'count' }] });

test('dialects cover the SQL engines and nothing else', () => {
  assert.equal(chartDialect('duckdb'), 'duckdb');
  assert.equal(chartDialect('cockroachdb'), 'postgres');
  assert.equal(chartDialect('mariadb'), 'mysql');
  assert.equal(chartDialect('mssql'), 'sqlserver');
  for (const engine of ['mongodb', 'redis', 'cassandra', 'elasticsearch', undefined]) assert.equal(chartDialect(engine), null);
  assert.equal(quoteIdentifier('postgres', 'a"b'), '"a""b"');
  assert.equal(quoteIdentifier('mysql', 'a`b'), '`a``b`');
  assert.equal(quoteIdentifier('sqlserver', 'a]b'), '[a]]b]');
});

test('only a single read-only query is wrapped', () => {
  assert.deepEqual(wrappableQuery('SELECT * FROM t;', 'duckdb'), { query: 'SELECT * FROM t' });
  assert.ok('query' in wrappableQuery('-- note\nWITH a AS (SELECT 1) SELECT * FROM a', 'postgres'));
  assert.ok('query' in wrappableQuery('FROM sales', 'duckdb'));
  assert.ok('reason' in wrappableQuery('FROM sales', 'postgres'));
  assert.ok('reason' in wrappableQuery('SELECT 1; SELECT 2', 'duckdb'));
  assert.ok('reason' in wrappableQuery('DELETE FROM t', 'duckdb'));
  assert.ok('reason' in wrappableQuery('WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d', 'postgres'));
  assert.ok('reason' in wrappableQuery('SELECT * INTO copy FROM t', 'sqlserver'));
  assert.ok('reason' in wrappableQuery('SELECT * FROM t ORDER BY a', 'sqlserver'));
  assert.ok('query' in wrappableQuery('SELECT TOP 10 * FROM t ORDER BY a', 'sqlserver'));
  assert.ok('query' in wrappableQuery("SELECT 'ORDER BY' AS label FROM t", 'sqlserver'));
  assert.ok('reason' in wrappableQuery('WITH a AS (SELECT 1 x) SELECT * FROM a', 'sqlserver'));
  assert.ok('reason' in wrappableQuery('SELECT 1', 'mongodb'));
});

test('DuckDB groups the whole result with date_trunc', () => {
  const query = aggregateQuery('SELECT * FROM sales;', 'duckdb', config({ type: 'line', x: 'order_date', series: [{ column: 'revenue', agg: 'sum' }], groupBy: 'region' }), 'time', 'month');
  assert.equal(query.sql, `SELECT date_trunc('month', rowset_chart."order_date") AS "order_date", rowset_chart."region" AS "region", SUM(rowset_chart."revenue") AS "Sum of revenue"\nFROM (\nSELECT * FROM sales\n) AS rowset_chart\nGROUP BY date_trunc('month', rowset_chart."order_date"), rowset_chart."region"\nORDER BY "order_date"`);
  assert.deepEqual([query.x, query.group, query.series], ['order_date', 'region', ['Sum of revenue']]);
});

test('every dialect has its own bucket and aggregate syntax', () => {
  const monthly = (engine) => aggregateQuery('SELECT * FROM t', engine, config({ type: 'line', x: 'd', series: [{ column: 'v', agg: 'avg' }] }), 'time', 'month').sql;
  assert.match(monthly('postgres'), /date_trunc\('month', rowset_chart\."d"\)/);
  assert.match(monthly('clickhouse'), /toStartOfMonth\(rowset_chart\.`d`\)/);
  assert.match(monthly('sqlite'), /strftime\('%Y-%m-01', rowset_chart\."d"\)/);
  assert.match(monthly('mysql'), /DATE_FORMAT\(rowset_chart\.`d`, '%Y-%m-01'\)/);
  assert.match(monthly('sqlserver'), /DATEFROMPARTS\(YEAR\(rowset_chart\.\[d\]\), MONTH\(rowset_chart\.\[d\]\), 1\)/);
  assert.match(monthly('sqlserver'), /AVG\(CAST\(rowset_chart\.\[v\] AS float\)\)/);
  assert.match(monthly('sqlserver'), /GROUP BY DATEFROMPARTS/, 'SQL Server groups by the expression, not its alias');
  const counted = aggregateQuery('SELECT * FROM t', 'mysql', byRegion, 'category', 'none').sql;
  assert.match(counted, /SUM\(rowset_chart\.`revenue`\) AS `Sum of revenue`, COUNT\(\*\) AS `Count`/);
});

test('median exists only where the engine has it', () => {
  const median = config({ type: 'bar', x: 'region', series: [{ column: 'v', agg: 'median' }] });
  assert.match(aggregateQuery('SELECT * FROM t', 'duckdb', median, 'category', 'none').sql, /median\(rowset_chart\."v"\)/);
  assert.match(aggregateQuery('SELECT * FROM t', 'postgres', median, 'category', 'none').sql, /percentile_cont\(0\.5\) WITHIN GROUP \(ORDER BY rowset_chart\."v"\)/);
  assert.match(aggregateQuery('SELECT * FROM t', 'mysql', median, 'category', 'none').reason, /Median/);
});

test('raw-row charts and unaggregated measures stay on the loaded rows', () => {
  assert.ok('reason' in aggregateQuery('SELECT * FROM t', 'duckdb', config({ type: 'scatter', x: 'a', series: [{ column: 'b', agg: 'none' }] }), 'number', 'none'));
  assert.ok('reason' in aggregateQuery('SELECT * FROM t', 'duckdb', config({ type: 'bar', x: 'a', series: [{ column: 'b', agg: 'none' }] }), 'category', 'none'));
  assert.ok('reason' in aggregateQuery('SELECT * FROM t', 'duckdb', config({ type: 'histogram', series: [{ column: 'b', agg: 'none' }] }), null, 'none'));
});

test('heatmap groups by X and Y; pie by its categories only', () => {
  const heat = aggregateQuery('SELECT * FROM t', 'duckdb', config({ type: 'heatmap', x: 'day', roles: { y: 'hour' }, series: [{ column: 'v', agg: 'sum' }] }), 'category', 'none');
  assert.match(heat.sql, /GROUP BY rowset_chart\."day", rowset_chart\."hour"/);
  const pie = aggregateQuery('SELECT * FROM t', 'duckdb', config({ type: 'pie', x: 'region', groupBy: 'channel', series: [{ column: 'v', agg: 'sum' }, { column: 'w', agg: 'sum' }] }), 'category', 'none');
  assert.equal(pie.group, null);
  assert.deepEqual(pie.series, ['Sum of v']);
});

test('time span query for picking a bucket', () => {
  assert.equal(timeSpanQuery('SELECT * FROM t;', 'duckdb', 'd'), 'SELECT MIN(rowset_chart."d") AS "low", MAX(rowset_chart."d") AS "high", COUNT(DISTINCT rowset_chart."d") AS "distinct_count"\nFROM (\nSELECT * FROM t\n) AS rowset_chart');
  assert.equal(timeSpanQuery('SELECT 1', 'redis', 'd'), null);
});

test('aggregated results draw the same chart with the original names', () => {
  const chart = config({ type: 'bar', x: 'region', series: [{ column: 'revenue', agg: 'sum' }, { column: 'units', agg: 'avg', type: 'line' }], limit: 5 });
  const query = aggregateQuery('SELECT * FROM t', 'duckdb', chart, 'category', 'none');
  const drawn = aggregatedConfig(chart, query);
  assert.deepEqual(drawn.series.map(s => [s.column, s.agg, s.name, s.foldable, s.type]), [['Sum of revenue', 'sum', 'Sum of revenue', true, undefined], ['Average of units', 'sum', 'Average of units', false, 'line']]);
  const clash = aggregateQuery('SELECT * FROM t', 'duckdb', config({ type: 'bar', x: 'Count', series: [{ column: '', agg: 'count' }] }), 'category', 'none');
  assert.deepEqual([clash.x, clash.series[0]], ['Count', 'Count (2)']);
});
