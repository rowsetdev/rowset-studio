import test from 'node:test';
import assert from 'node:assert/strict';
import { detectFormat, jsonCellText, jsonPreview } from './jsonRecords.ts';

test('the format comes from the name, or from what the file starts with', () => {
  assert.equal(detectFormat('orders.csv', 'id,name\n1,Ada'), 'csv');
  assert.equal(detectFormat('orders.json', '[{"id":1}]'), 'json');
  assert.equal(detectFormat('orders.jsonl', '{"id":1}'), 'ndjson');
  // mongoexport writes .json holding one document per line.
  assert.equal(detectFormat('orders.json', '{"id":1}\n{"id":2}'), 'ndjson');
  // A name that says nothing is decided by the contents.
  assert.equal(detectFormat('export.txt', '[{"id":1}]'), 'json');
  assert.equal(detectFormat('export.txt', 'id;name\n1;Ada'), 'csv');
});

test('an array of documents previews in field order', () => {
  const preview = jsonPreview('[{"name":"Ada","id":1},{"id":2,"name":"Grace"}]', 'json');
  assert.deepEqual(preview.fields, ['name', 'id']);
  assert.deepEqual(preview.rows, [['Ada', '1'], ['Grace', '2']]);
});

test('one document per line previews the same way', () => {
  const preview = jsonPreview('{"id":1,"paid":true}\n{"id":2,"paid":false}\n', 'ndjson');
  assert.deepEqual(preview.fields, ['id', 'paid']);
  assert.deepEqual(preview.rows, [['1', 'true'], ['2', 'false']]);
});

test('a field only some documents carry still gets a column', () => {
  const preview = jsonPreview('[{"id":1},{"id":2,"note":"late"}]', 'json');
  assert.deepEqual(preview.fields, ['id', 'note']);
  assert.deepEqual(preview.rows, [['1', ''], ['2', 'late']]);
});

test('the document the sample was cut through is dropped, not shown broken', () => {
  // The preview reads the first 256 KB of the file, which almost never ends
  // on a document boundary.
  const preview = jsonPreview('[{"id":1,"name":"Ada"},{"id":2,"na', 'json');
  assert.deepEqual(preview.rows, [['1', 'Ada']]);
  const lines = jsonPreview('{"id":1}\n{"id":2}\n{"id', 'ndjson');
  assert.deepEqual(lines.rows, [['1'], ['2']]);
});

test('a nested value keeps its JSON, as the server writes it', () => {
  const preview = jsonPreview('[{"tags":["a","b"],"meta":{"k":1},"note":null}]', 'json');
  assert.deepEqual(preview.rows, [['["a","b"]', '{"k":1}', '']]);
});

test('a brace inside a string does not end a document', () => {
  const preview = jsonPreview('[{"note":"} not the end {","id":1}]', 'json');
  assert.deepEqual(preview.rows, [['} not the end {', '1']]);
  const escaped = jsonPreview('[{"note":"a \\\\\\" } b","id":2}]', 'json');
  assert.equal(escaped.rows.length, 1);
});

test('a value becomes the text a column holds', () => {
  assert.equal(jsonCellText(null), '');
  assert.equal(jsonCellText(undefined), '');
  assert.equal(jsonCellText('x'), 'x');
  assert.equal(jsonCellText(3.5), '3.5');
  assert.equal(jsonCellText(false), 'false');
});

test('the preview stops at the row count it was given', () => {
  const documents = Array.from({ length: 200 }, (_, i) => `{"id":${i}}`);
  assert.equal(jsonPreview(`[${documents.join(',')}]`, 'json', 50).rows.length, 50);
  assert.equal(jsonPreview(documents.join('\n'), 'ndjson', 50).rows.length, 50);
});
