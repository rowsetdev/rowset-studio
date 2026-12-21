import test from 'node:test';
import assert from 'node:assert/strict';
import { compareRows, readStatement, syncDraft } from './dataCompare.ts';

const columns = ['id', 'name', 'total'];
const source = { columns, rows: [[1, 'Ada', 10], [2, 'Grace', 20], [3, 'Alan', 30]] };

test('rows are matched on the key, not on their position', () => {
  // The same rows in a different order are not a difference.
  const target = { columns, rows: [[3, 'Alan', 30], [1, 'Ada', 10], [2, 'Grace', 20]] };
  assert.deepEqual(compareRows(source, target, [0]).differences, []);
});

test('a row only one side has is reported as added or removed', () => {
  const target = { columns, rows: [[1, 'Ada', 10], [4, 'Edsger', 40]] };
  const { differences } = compareRows(source, target, [0]);
  assert.deepEqual(differences.map(d => [d.status, d.key[0]]).sort(), [['add', 2], ['add', 3], ['remove', 4]]);
});

test('a changed row names the columns that changed', () => {
  const target = { columns, rows: [[1, 'Ada', 99], [2, 'Grace', 20], [3, 'Alan L.', 30]] };
  const { differences } = compareRows(source, target, [0]);
  assert.equal(differences.length, 2);
  assert.deepEqual(differences.find(d => d.key[0] === 1).columns, [2]);
  assert.deepEqual(differences.find(d => d.key[0] === 3).columns, [1]);
});

test('NULL matches NULL, and does not match the empty string', () => {
  const a = { columns, rows: [[1, null, 1]] };
  const b = { columns, rows: [[1, null, 1]] };
  assert.deepEqual(compareRows(a, b, [0]).differences, []);
  const c = { columns, rows: [[1, '', 1]] };
  assert.equal(compareRows(a, c, [0]).differences.length, 1);
});

test('a key that is not unique is counted rather than guessed at', () => {
  const a = { columns, rows: [[1, 'Ada', 10], [1, 'Ada', 11]] };
  const b = { columns, rows: [[1, 'Ada', 10]] };
  const { duplicateKeys } = compareRows(a, b, [0]);
  assert.equal(duplicateKeys, 1);
});

test('a key can be more than one column', () => {
  const two = ['tenant', 'id', 'name'];
  const a = { columns: two, rows: [['x', 1, 'Ada'], ['y', 1, 'Grace']] };
  const b = { columns: two, rows: [['x', 1, 'Ada'], ['y', 1, 'Grace B.']] };
  const { differences } = compareRows(a, b, [0, 1]);
  assert.equal(differences.length, 1);
  assert.deepEqual(differences[0].key, ['y', 1]);
});

test('the read statement orders by the key so both sides are read alike', () => {
  const sql = readStatement('postgres', 'public', 'orders', ['id', 'total'], [0], 50000);
  assert.equal(sql, 'SELECT "id", "total" FROM "public"."orders" ORDER BY "id" LIMIT 50000');
});

test('SQL Server limits rows with TOP and preserves composite key ordering', () => {
  for (const engine of ['mssql', 'sqlserver']) {
    assert.equal(readStatement(engine, 'sales', 'order]items', ['tenant', 'id', 'total'], [0, 1], 1000),
      'SELECT TOP (1000) [tenant], [id], [total] FROM [sales].[order]]items] ORDER BY [tenant], [id]');
    assert.equal(readStatement(engine, '', 'orders', ['id'], [], 10), 'SELECT TOP (10) [id] FROM [orders]');
  }
});

test('the sync draft inserts, updates, and leaves deletes commented out', () => {
  const target = { columns, rows: [[1, 'Ada', 99], [4, 'Edsger', 40]] };
  const { differences } = compareRows(source, target, [0]);
  const sql = syncDraft('postgres', '', 'people', columns, [0], differences);
  assert.match(sql, /INSERT INTO "people" \("id", "name", "total"\) VALUES \(2, 'Grace', 20\);/);
  assert.match(sql, /UPDATE "people" SET "total" = 10 WHERE "id" = 1;/);
  // The one statement that cannot be taken back is not left ready to run.
  assert.match(sql, /^-- DELETE FROM "people" WHERE "id" = 4;$/m);
  assert.doesNotMatch(sql, /^DELETE/m);
});

test('an identical pair of tables drafts nothing to run', () => {
  const sql = syncDraft('postgres', '', 'people', columns, [0], []);
  assert.match(sql, /The compared rows are the same/);
  assert.doesNotMatch(sql, /^(INSERT|UPDATE|DELETE)/m);
});

test('a value with a quote in it is escaped in the draft', () => {
  const a = { columns, rows: [[1, "O'Hare", 1]] };
  const b = { columns, rows: [] };
  const { differences } = compareRows(a, b, [0]);
  assert.match(syncDraft('postgres', '', 'people', columns, [0], differences), /'O''Hare'/);
});
