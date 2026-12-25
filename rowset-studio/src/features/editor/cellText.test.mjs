import test from 'node:test';
import assert from 'node:assert/strict';
import { cellPreview, cellText, isShortened } from './cellText.ts';

test('a cell shows the start of a long value and all of a short one', () => {
  assert.equal(cellPreview('short'), 'short');
  assert.equal(cellPreview('x'.repeat(5000)).length, 301);
  assert.equal(cellPreview({ a: 1 }), '{"a":1}');
  assert.equal(cellText(null), '');
});

test('a value Core sent only the start of is recognised', () => {
  assert.equal(isShortened('abc\n... 1.0 MB of 5.0 MB shown. Export the table, or select a part of this value, to read all of it.'), true);
  assert.equal(isShortened('someone wants to read all of it.'), false);
  assert.equal(isShortened(null), false);
});
