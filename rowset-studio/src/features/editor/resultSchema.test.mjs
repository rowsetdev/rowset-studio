import test from 'node:test';
import assert from 'node:assert/strict';
import { parseReference, resultColumns, starColumns } from './resultSchema.ts';

const orders = { name: 'orders', columns: [
  { name: 'id', dataType: 'bigint', nullable: false, pk: true },
  { name: 'customer_id', dataType: 'integer', nullable: true, references: 'public.customers.id' },
] };
const customers = { name: 'customers', columns: [{ name: 'id', dataType: 'integer', nullable: false, pk: true }] };
const dotted = { name: 'a.b', columns: [{ name: 'c.d', dataType: 'integer', nullable: false }] };
const schema = { schemas: [{ name: 'public', tables: [orders, customers, dotted] }] };

test('origins give the declared type, the primary key and the foreign key', () => {
  const columns = resultColumns({
    columns: ['id', 'buyer', 'n'],
    columnTypes: ['INT8', 'INT4', 'INT8'],
    columnOrigins: [{ schema: 'public', table: 'orders', column: 'id' }, { schema: 'public', table: 'orders', column: 'customer_id' }, null],
  }, schema);
  assert.deepEqual(columns, [
    { type: 'bigint', primaryKey: true, references: undefined },
    { type: 'integer', primaryKey: false, references: { schema: 'public', table: 'customers', column: 'id' } },
    { type: 'int8', primaryKey: false, references: undefined },
  ]);
});

test('a plain SELECT * is matched to its table without origins', () => {
  const names = ['id', 'customer_id'];
  for (const sql of ['select * from orders', 'SELECT * FROM "public"."orders" LIMIT 100;', 'SELECT TOP (100) * FROM [public].[orders] WHERE id = 1', 'select * from `orders` order by id']) {
    assert.equal(starColumns(sql, names, schema)?.length, 2, sql);
  }
  for (const sql of ['select id, customer_id from orders', 'select * from orders o', 'select * from orders, customers', 'select * from orders join customers on true', 'select * from orders where id = 1 union select * from x', 'select * from missing']) {
    assert.equal(starColumns(sql, names, schema), undefined, sql);
  }
  assert.equal(starColumns('select * from orders', ['id'], schema), undefined);
});

test('a table name found in two schemas is not guessed at', () => {
  const two = { schemas: [...schema.schemas, { name: 'old', tables: [orders] }] };
  assert.equal(starColumns('select * from orders', ['id', 'customer_id'], two), undefined);
  assert.equal(starColumns('select * from old.orders', ['id', 'customer_id'], two)?.length, 2);
});

test('references with dots in their names are read from the schema', () => {
  assert.deepEqual(parseReference('public.a.b.c.d', schema), { schema: 'public', table: 'a.b', column: 'c.d' });
  assert.deepEqual(parseReference('x.y.z'), { schema: 'x', table: 'y', column: 'z' });
  assert.equal(parseReference('x.y'), undefined);
});
