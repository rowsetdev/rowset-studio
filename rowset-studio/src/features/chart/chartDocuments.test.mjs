import { test } from 'node:test';
import assert from 'node:assert/strict';
import { documentRows } from './chartDocuments.ts';
import { columnKinds, suggestChart, buildChart } from './chartData.ts';

test('MongoDB documents open into fields; typed values stay values', () => {
  const result = { columns: ['document'], columnTypes: ['BSON'], rowCount: 3, durationMs: 1, rows: [
    [{ _id: { $oid: 'a1' }, order_date: { $date: '2024-01-01T00:00:00Z' }, region: 'EMEA', revenue: { $numberDecimal: '10.50' }, customer: { city: 'Izmir', tier: 2 } }],
    [{ _id: { $oid: 'a2' }, order_date: { $date: '2024-01-02T00:00:00Z' }, region: 'APAC', revenue: 5, customer: { city: 'Ankara' } }],
    [{ _id: { $oid: 'a3' }, order_date: { $date: { $numberLong: '1704240000000' } }, region: 'EMEA', revenue: 7.25, tags: ['x'] }],
  ] };
  const flat = documentRows(result);
  assert.deepEqual(flat.columns, ['_id', 'order_date', 'region', 'revenue', 'customer.city', 'customer.tier', 'tags']);
  assert.deepEqual(flat.rows[1], [{ $oid: 'a2' }, { $date: '2024-01-02T00:00:00Z' }, 'APAC', 5, 'Ankara', null, null]);
  assert.deepEqual(columnKinds(flat).slice(1, 4), ['time', 'category', 'number']);
  const config = suggestChart(flat);
  assert.equal(config.type, 'line');
  assert.equal(config.x, 'order_date');
  assert.ok(buildChart(flat, config).model);
});

test('Elasticsearch hits chart their _source fields; the meta row is left out', () => {
  const result = { columns: ['document'], rowCount: 2, durationMs: 1, rows: [
    [{ _aggregations: { by: {} } }],
    [{ _id: '1', _index: 'logs', _source: { status: 200, bytes: 512 } }],
  ] };
  const flat = documentRows(result);
  assert.deepEqual(flat.columns, ['_id', '_index', 'status', 'bytes']);
  assert.deepEqual(flat.rows[1], ['1', 'logs', 200, 512]);
});

test('ordinary results are left alone', () => {
  assert.equal(documentRows({ columns: ['a', 'b'], rows: [[1, 2]] }), null);
  assert.equal(documentRows({ columns: ['n'], rows: [[1], [2]] }), null);
  assert.equal(documentRows({ columns: ['document'], rows: [] }), null);
});
