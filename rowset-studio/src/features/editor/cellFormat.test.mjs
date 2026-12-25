import test from 'node:test';
import assert from 'node:assert/strict';
import { ExactNumber, dateHint, dateText, digitGroups, documentPreview, isDocument, isRightAligned, parseDocument, shownText } from './cellFormat.ts';

const joined = value => { const groups = digitGroups(value); return groups && groups.sign + groups.groups.join(' ') + groups.rest; };

test('numbers are grouped on their text, so no digit changes', () => {
  assert.equal(joined(1234567), '1 234 567');
  assert.equal(joined('-9223372036854775808'), '-9 223 372 036 854 775 808');
  assert.equal(joined('12345.678901234567890'), '12 345.678901234567890');
  for (const value of [2026, 999, 1e30, 'NaN', '$1,000.00', '12345abc', null, true, {}]) assert.equal(joined(value), null, String(value));
});

test('numbers and decimals sent as text line up on the right', () => {
  assert.ok(isRightAligned('NUMERIC', '12.50'));
  assert.ok(isRightAligned('Nullable(Int64)', '9007199254740993'));
  assert.ok(isRightAligned('UNSIGNED BIGINT', '18446744073709551615'));
  assert.ok(isRightAligned(undefined, 5));
  assert.ok(!isRightAligned('TEXT', '12'));
  assert.ok(!isRightAligned('INTERVAL', '1 day'));
  assert.ok(!isRightAligned('INT4', null));
});

test('dates read the same whatever the engine sent, and never move to another zone', () => {
  assert.equal(dateText('2026-12-25T10:00:00Z', 'TIMESTAMPTZ'), '2026-12-25 10:00:00+00:00');
  assert.equal(dateText('2026-12-25 10:00:00.5+03', 'timestamp with time zone'), '2026-12-25 10:00:00.5+03:00');
  assert.equal(dateText('2026-12-25 10:00:00-0530', 'DATETIMEOFFSET'), '2026-12-25 10:00:00-05:30');
  assert.equal(dateText('2026-12-25T10:00:00', 'DATETIME'), '2026-12-25 10:00:00');
  assert.equal(dateText('2026-12-25', 'DATE'), '2026-12-25');
  // Text that happens to look like a date, and dates JavaScript cannot hold.
  assert.equal(dateText('2026-12-25T10:00:00Z', 'TEXT'), null);
  assert.equal(dateText('infinity', 'TIMESTAMPTZ'), null);
  assert.equal(dateText('\\x00000000000007d1', 'TIMESTAMP'), null);
});

test('hovering a date tells its zone and its age', () => {
  const now = new Date(2026, 11, 28, 12, 0, 0).getTime();
  assert.match(dateHint('2026-12-25', 'DATE', now), /^Friday,? 25 December 2026 · 3 days ago$/);
  assert.match(dateHint('2026-12-29', 'DATE', now), /tomorrow$/);
  assert.match(dateHint('2026-12-28 09:00:00', 'TIMESTAMP', now), /^No time zone stored · 3 hours ago if this is local time$/);
  const instant = Date.parse('2026-12-25T10:00:00Z');
  assert.match(dateHint('2026-12-25 13:00:00.123456+03:00', 'TIMESTAMPTZ', instant + 7_200_200), /^Time zone UTC\+03:00 · .* on this computer · 2 hours ago$/);
  assert.equal(dateHint('2026-13-45', 'DATE', now), null);
  assert.equal(dateHint('x', 'DATE', now), null);
});

test('NULL, an empty text and the text NULL are told apart by the grid', () => {
  assert.equal(shownText(null), 'NULL');
  assert.equal(shownText(''), 'empty');
  assert.equal(shownText('NULL'), 'NULL');
  assert.equal(shownText(0), '0');
  assert.equal(shownText(false), '✓'); // measured only: both marks are one character
});

test('documents are recognised by their column or by being one', () => {
  assert.ok(isDocument({ a: 1 }));
  assert.ok(isDocument('{"a":1}', 'JSONB'));
  assert.ok(!isDocument('{"a":1}', 'TEXT'));
  assert.ok(!isDocument('5', 'JSONB'));
  assert.ok(!isDocument('{a,b}', '_TEXT'));
  assert.ok(!isDocument(null, 'JSON'));
  assert.equal(documentPreview('{\n  "a": 1,\n  "b": 2\n}'), '{ "a": 1, "b": 2 }');
  assert.ok(documentPreview({ text: 'x'.repeat(5000) }).length < 400);
});

test('the tree reads documents without rounding long numbers', () => {
  assert.deepEqual(parseDocument('{"a":[1,null,"x"]}'), { a: [1, null, 'x'] });
  assert.equal(parseDocument('[1'), undefined);
  assert.equal(parseDocument('plain'), undefined);
  const exact = parseDocument('{"id":9223372036854775807,"n":12}');
  assert.equal(exact.n, 12);
  assert.ok(exact.id instanceof ExactNumber && exact.id.text === '9223372036854775807');
});
