import test from 'node:test';
import assert from 'node:assert/strict';
import { aggregate, autoBucket, binEdges, boxStats, bucketStart, buildChart, columnKind, defaultConfig, quantile, reconcileConfig, suggestChart, toNumber, toTime } from './chartData.ts';

const config = (overrides) => ({ ...defaultConfig(), ...overrides });

test('numbers arrive as numbers or as text (DECIMAL, HUGEINT, Mongo wrappers)', () => {
  assert.equal(toNumber(3), 3);
  assert.equal(toNumber('3.50'), 3.5);
  assert.equal(toNumber('170141183460469231731687303715884105727') > 1e38, true);
  assert.equal(toNumber('-1e3'), -1000);
  assert.equal(toNumber({ $numberDecimal: '12.5' }), 12.5);
  assert.equal(toNumber({ $numberLong: '7' }), 7);
  assert.equal(toNumber('12 apples'), null);
  assert.equal(toNumber(''), null);
  assert.equal(toNumber(null), null);
  assert.equal(toNumber(NaN), null);
});

test('times are read as UTC, with zones applied', () => {
  assert.equal(toTime('2026-01-02'), Date.UTC(2026, 0, 2));
  assert.equal(toTime('2026-01-02 03:04:05'), Date.UTC(2026, 0, 2, 3, 4, 5));
  assert.equal(toTime('2026-01-02T03:04:05.123Z'), Date.UTC(2026, 0, 2, 3, 4, 5, 123));
  assert.equal(toTime('2026-01-02 03:04:05+02:00'), Date.UTC(2026, 0, 2, 1, 4, 5));
  assert.equal(toTime('2026-01-02 03:04:05-0530'), Date.UTC(2026, 0, 2, 8, 34, 5));
  assert.equal(toTime({ $date: '2026-01-02T00:00:00Z' }), Date.UTC(2026, 0, 2));
  assert.equal(toTime({ $date: { $numberLong: '1767312000000' } }), 1767312000000);
  assert.equal(toTime('not a date'), null);
  assert.equal(toTime(20260102), null);
});

test('column kinds follow type names of every engine, and values when there is no type', () => {
  for (const type of ['INTEGER', 'BIGINT', 'DECIMAL(10,2)', 'HUGEINT', 'numeric', 'float8', 'Int64', 'UInt8', 'Nullable(Float64)', 'money', 'tinyint', 'double precision', 'Decimal(18, 4)']) assert.equal(columnKind(type, []), 'number', type);
  for (const type of ['DATE', 'TIMESTAMP', 'TIMESTAMPTZ', 'timestamp with time zone', 'datetime', 'datetime2', 'DateTime64(3)', 'Date32', 'smalldatetime', 'datetimeoffset', 'timestamp without time zone']) assert.equal(columnKind(type, []), 'time', type);
  for (const type of ['VARCHAR', 'text', 'BOOLEAN', 'bool', 'INTEGER[]', 'STRUCT("A" INTEGER)', 'INTERVAL', 'json', 'uuid', 'Array(Int32)', 'LowCardinality(String)']) assert.equal(columnKind(type, []), 'category', type);
  assert.equal(columnKind('TEXT', ['2026-01-01', '2026-02-01']), 'time', 'SQLite keeps dates as TEXT');
  assert.equal(columnKind(undefined, [1, 2, '3']), 'number');
  assert.equal(columnKind(undefined, ['2026-01-01T00:00:00Z']), 'time');
  assert.equal(columnKind(undefined, ['a', 1]), 'category');
  assert.equal(columnKind('', [null, null]), 'category');
});

test('aggregations', () => {
  assert.equal(aggregate([1, 2, 3], 'sum'), 6);
  assert.equal(aggregate([1, 2, 3], 'avg'), 2);
  assert.equal(aggregate([1, 5, 3], 'min'), 1);
  assert.equal(aggregate([1, 5, 3], 'max'), 5);
  assert.equal(aggregate([1, 5, 3, 4], 'median'), 3.5);
  assert.equal(aggregate([], 'count', [1, null, 'x']), 2);
  assert.equal(aggregate([], 'countDistinct', ['a', 'a', 'b', null]), 2);
  assert.equal(aggregate([], 'sum'), null);
  assert.equal(quantile([1, 2, 3, 4], 0.25), 1.75);
});

test('time buckets start in UTC, weeks on Monday', () => {
  const t = Date.UTC(2026, 4, 14, 13, 45, 10); // Thursday
  assert.equal(bucketStart(t, 'minute'), Date.UTC(2026, 4, 14, 13, 45));
  assert.equal(bucketStart(t, 'hour'), Date.UTC(2026, 4, 14, 13));
  assert.equal(bucketStart(t, 'day'), Date.UTC(2026, 4, 14));
  assert.equal(bucketStart(t, 'week'), Date.UTC(2026, 4, 11));
  assert.equal(bucketStart(t, 'month'), Date.UTC(2026, 4, 1));
  assert.equal(bucketStart(t, 'quarter'), Date.UTC(2026, 3, 1));
  assert.equal(bucketStart(t, 'year'), Date.UTC(2026, 0, 1));
  const days = Array.from({ length: 730 }, (_, i) => Date.UTC(2024, 0, 1 + i));
  assert.equal(autoBucket(days), 'week');
  assert.equal(autoBucket(days.slice(0, 300)), 'none');
});

const sales = {
  columns: ['order_date', 'region', 'revenue', 'units'],
  columnTypes: ['DATE', 'VARCHAR', 'DECIMAL(10,2)', 'INTEGER'],
  rows: [
    ['2026-01-01', 'EMEA', '10.50', 1],
    ['2026-01-01', 'APAC', '5.00', 2],
    ['2026-01-02', 'EMEA', '7.25', 3],
    ['2026-01-03', 'APAC', null, 4],
    ['bad', 'EMEA', '1', 1],
  ],
};

test('bar by category sums repeated categories, sorts and folds into Other', () => {
  const built = buildChart(sales, config({ type: 'bar', x: 'region', series: [{ column: 'revenue', agg: 'sum' }], sort: 'value-desc' }));
  assert.equal(built.model.kind, 'cartesian');
  assert.deepEqual(built.model.x, ['EMEA', 'APAC']);
  assert.deepEqual(built.model.series[0].values, [18.75, 5]);
  assert.equal(built.model.series[0].name, 'Sum of revenue');
  const top1 = buildChart(sales, config({ type: 'bar', x: 'region', series: [{ column: 'units', agg: 'sum' }], limit: 1 }));
  assert.deepEqual(top1.model.x, ['APAC', 'Other']);
  assert.deepEqual(top1.model.series[0].values, [6, 5]);
  assert.equal(top1.folded, 1);
});

test('time axis is sorted, bucketed and skips unreadable rows', () => {
  const built = buildChart(sales, config({ type: 'line', x: 'order_date', series: [{ column: 'units', agg: 'sum' }], bucket: 'day' }));
  assert.equal(built.model.xKind, 'time');
  assert.deepEqual(built.model.x, [Date.UTC(2026, 0, 1), Date.UTC(2026, 0, 2), Date.UTC(2026, 0, 3)]);
  assert.deepEqual(built.model.series[0].values, [3, 3, 4]);
  assert.equal(built.rowsSkipped, 1);
  const monthly = buildChart(sales, config({ type: 'line', x: 'order_date', series: [{ column: 'units', agg: 'sum' }], bucket: 'month' }));
  assert.deepEqual(monthly.model.series[0].values, [10]);
});

test('group by makes one series per value; several measures make a combo', () => {
  const grouped = buildChart(sales, config({ type: 'bar', x: 'order_date', series: [{ column: 'units', agg: 'sum' }], groupBy: 'region', bucket: 'none' }));
  assert.deepEqual(grouped.model.series.map(s => s.name), ['APAC', 'EMEA'], 'split series come in name order');
  assert.deepEqual(grouped.model.series[0].values, [2, null, 4]);
  assert.deepEqual(grouped.model.series[1].values, [1, 3, null]);
  const combo = buildChart(sales, config({ type: 'bar', x: 'region', series: [{ column: 'revenue', agg: 'sum' }, { column: 'units', agg: 'avg', type: 'line', axis: 'right' }] }));
  assert.equal(combo.model.series[1].type, 'line');
  assert.equal(combo.model.series[1].axis, 'right');
  assert.equal(combo.model.series[1].name, 'Average of units');
});

test('count needs no measure column; no X charts rows in order', () => {
  const counted = buildChart(sales, config({ type: 'bar', x: 'region', series: [{ column: '', agg: 'count' }] }));
  assert.deepEqual(counted.model.x, ['APAC', 'EMEA']);
  assert.deepEqual(counted.model.series[0].values, [2, 3]);
  const rows = buildChart(sales, config({ type: 'line', x: null, series: [{ column: 'units', agg: 'none' }] }));
  assert.deepEqual(rows.model.x, [1, 2, 3, 4, 5]);
});

test('pie adds slices up and drops zeros', () => {
  const pie = buildChart(sales, config({ type: 'pie', x: 'region', series: [{ column: 'units', agg: 'sum' }], sort: 'value-desc' }));
  assert.deepEqual(pie.model.slices, [{ name: 'APAC', value: 6 }, { name: 'EMEA', value: 5 }]);
});

test('scatter and bubble read pairs; bubble needs a size', () => {
  const scatter = buildChart(sales, config({ type: 'scatter', x: 'units', series: [{ column: 'revenue', agg: 'none' }] }));
  assert.equal(scatter.model.series[0].points.length, 4);
  const noSize = buildChart(sales, config({ type: 'bubble', x: 'units', series: [{ column: 'revenue', agg: 'none' }] }));
  assert.match(noSize.problem, /bubble size/);
  const bubble = buildChart(sales, config({ type: 'bubble', x: 'units', series: [{ column: 'revenue', agg: 'none' }], roles: { size: 'units' } }));
  assert.deepEqual(bubble.model.sizeRange, [1, 3]);
});

test('histogram bins on round edges and counts every value once', () => {
  assert.deepEqual(binEdges([0, 9.9], 5), [0, 2, 4, 6, 8, 10]);
  const values = Array.from({ length: 1000 }, (_, i) => i % 100);
  const built = buildChart({ columns: ['v'], columnTypes: ['INTEGER'], rows: values.map(v => [v]) }, config({ type: 'histogram', series: [{ column: 'v', agg: 'none' }] }));
  const total = built.model.series[0].bins.reduce((sum, bin) => sum + bin.count, 0);
  assert.equal(total, 1000);
  assert.equal(binEdges([5, 5], 0).length, 2);
});

test('box plot uses Tukey whiskers and lists outliers', () => {
  const { stats, outliers } = boxStats([1, 2, 3, 4, 5, 6, 7, 8, 100]);
  assert.deepEqual(stats, [1, 3, 5, 7, 8]);
  assert.deepEqual(outliers, [100]);
  const built = buildChart(sales, config({ type: 'boxplot', x: 'region', series: [{ column: 'units', agg: 'none' }] }));
  assert.deepEqual(built.model.groups, ['EMEA', 'APAC']);
});

test('heatmap aggregates cells; candlestick merges a bucket; range takes min low and max high', () => {
  const heat = buildChart(sales, config({ type: 'heatmap', x: 'region', roles: { y: 'order_date' }, series: [{ column: 'units', agg: 'sum' }] }));
  assert.equal(heat.model.cells.length, 5);
  assert.equal(heat.model.max, 4);
  const prices = { columns: ['d', 'o', 'h', 'l', 'c'], columnTypes: ['DATE', 'DOUBLE', 'DOUBLE', 'DOUBLE', 'DOUBLE'], rows: [['2026-01-01', 10, 12, 9, 11], ['2026-01-01', 11, 15, 10, 14], ['2026-01-02', 14, 14, 12, 13]] };
  const candle = buildChart(prices, config({ type: 'candlestick', x: 'd', bucket: 'day', roles: { open: 'o', high: 'h', low: 'l', close: 'c' } }));
  assert.deepEqual(candle.model.ohlc, [[10, 14, 9, 15], [14, 13, 12, 14]]);
  const band = buildChart(prices, config({ type: 'range', x: 'd', bucket: 'day', roles: { low: 'l', high: 'h' }, series: [{ column: 'c', agg: 'avg' }] }));
  assert.deepEqual(band.model.low, [9, 12]);
  assert.deepEqual(band.model.high, [15, 14]);
  assert.deepEqual(band.model.mid.values, [12.5, 13]);
});

test('suggestions pick what a person would', () => {
  const overTime = suggestChart(sales);
  assert.equal(overTime.type, 'line');
  assert.equal(overTime.x, 'order_date');
  assert.deepEqual(overTime.series.map(s => s.column), ['revenue', 'units']);
  const byRegion = suggestChart({ columns: ['region', 'total'], columnTypes: ['VARCHAR', 'DOUBLE'], rows: [['a', 1], ['b', 2]] });
  assert.equal(byRegion.type, 'bar');
  assert.equal(byRegion.series[0].agg, 'none');
  const pairs = suggestChart({ columns: ['id', 'price', 'qty'], columnTypes: ['INTEGER', 'DOUBLE', 'INTEGER'], rows: [[1, 2, 3]] });
  assert.equal(pairs.type, 'scatter');
  assert.equal(pairs.x, 'price');
  const one = suggestChart({ columns: ['latency_ms'], columnTypes: ['DOUBLE'], rows: [[1]] });
  assert.equal(one.type, 'histogram');
  const names = suggestChart({ columns: ['name'], columnTypes: ['VARCHAR'], rows: [['a'], ['a'], ['b']] });
  assert.equal(names.series[0].agg, 'count');
  const split = suggestChart({ columns: ['day', 'region', 'revenue'], columnTypes: ['DATE', 'VARCHAR', 'DOUBLE'], rows: [['2026-01-01', 'a', 1], ['2026-01-01', 'b', 2]] });
  assert.equal(split.groupBy, 'region');
});

test('a saved chart is dropped when its columns are gone', () => {
  const saved = config({ x: 'region', series: [{ column: 'revenue', agg: 'sum' }] });
  assert.ok(reconcileConfig(saved, sales));
  assert.equal(reconcileConfig({ ...saved, x: 'country' }, sales), null);
  assert.equal(reconcileConfig({ ...saved, series: [{ column: 'profit', agg: 'sum' }] }, sales), null);
});

test('empty results explain themselves', () => {
  assert.match(buildChart({ columns: ['a'], rows: [] }, config({})).problem, /no rows/);
  assert.match(buildChart(sales, config({ type: 'bar', x: 'region', series: [] })).problem, /measure/);
});

test('switching type fills in what the new type needs', async () => {
  const { adaptConfig } = await import('./chartData.ts');
  const prices = { columns: ['day', 'symbol', 'open_price', 'high_price', 'low_price', 'close_price', 'volume'], columnTypes: ['DATE', 'VARCHAR', 'DOUBLE', 'DOUBLE', 'DOUBLE', 'DOUBLE', 'BIGINT'], rows: [['2026-01-01', 'A', 1, 2, 0.5, 1.5, 100], ['2026-01-01', 'B', 2, 3, 1.5, 2.5, 50]] };
  const start = suggestChart(prices);
  const stock = adaptConfig(start, 'candlestick', prices);
  assert.deepEqual(stock.roles, { open: 'open_price', high: 'high_price', low: 'low_price', close: 'close_price' });
  assert.equal(stock.x, 'day');
  const band = adaptConfig(start, 'range', prices);
  assert.deepEqual([band.roles.low, band.roles.high], ['low_price', 'high_price']);
  const heat = adaptConfig(start, 'heatmap', prices);
  assert.equal(heat.roles.y, 'symbol');
  const bubble = adaptConfig(start, 'bubble', prices);
  assert.ok(bubble.roles.size && bubble.roles.size !== bubble.x);
  const pie = adaptConfig(adaptConfig(start, 'bar', prices), 'pie', prices);
  assert.equal(pie.x, 'symbol');
  assert.notEqual(pie.series[0].agg, 'none');
  const hist = adaptConfig(start, 'histogram', prices);
  assert.equal(hist.series.length, 1);
  assert.equal(adaptConfig(hist, 'bar', prices).series[0].agg, 'sum', 'back from a histogram the measure is summed again');
});
