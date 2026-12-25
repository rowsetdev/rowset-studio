import test from 'node:test';
import assert from 'node:assert/strict';
import { autoColumnWidths, densities, formatXml, gridWindow, gutterWidth, isXmlColumn, maxColumnWidth, maxOnlyColumnWidth, maxScrollHeight, minColumnWidth, measureText } from './gridLayout.ts';

test('a column is only as wide as what it holds', () => {
  const columns = ['id', 'session_id', 'login_name'];
  const rows = [[1, 220, 'NT AUTHORITY\\NETWORK SERVICE'], [2, 1096, 'app_event']];
  const widths = autoColumnWidths(columns, rows, ['INT', 'SMALLINT', 'NVARCHAR']);
  // Narrow data gets a narrow column; the old grid gave every one of these 120px.
  assert.ok(widths[0] < 80, `id column ${widths[0]}`);
  assert.ok(widths[1] < 100, `session_id column ${widths[1]}`);
  assert.ok(widths[2] > widths[1], 'a long value gets more room than a short one');
  for (const width of widths) {
    assert.ok(width >= minColumnWidth && width <= maxColumnWidth, `width ${width} out of range`);
  }
});

test('one very long value cannot push the other columns off screen', () => {
  const [width] = autoColumnWidths(['x', 'id'], [['y'.repeat(100000), 1]]);
  assert.equal(width, maxColumnWidth);
  // Alone, it has no other column to push away.
  assert.equal(autoColumnWidths(['x'], [['y'.repeat(100000)]])[0], maxOnlyColumnWidth);
});

test('a value that only grows at the end still fits', () => {
  const rows = Array.from({ length: 10000 }, (_, index) => ['p' + 10 ** Math.floor(index / 1000), 1]);
  const [width] = autoColumnWidths(['n', 'id'], rows);
  assert.ok(width > 'p1000000000'.length * 6, `width ${width}`);
});

test('a column with no rows is still wide enough for its name', () => {
  const [short, long] = autoColumnWidths(['id', 'a_rather_long_column_name'], []);
  assert.ok(long > short);
  assert.ok(short >= minColumnWidth);
});

test('the header leaves room for the type and the key marks', () => {
  const [plain, typed] = autoColumnWidths(['id', 'id'], [[1, 1]], ['', 'timestamp with time zone']);
  assert.ok(typed > plain);
  const [, marked] = autoColumnWidths(['a', 'customer_id'], [[1, 1]], ['', ''], 'dense', [0, 2]);
  assert.ok(marked > autoColumnWidths(['a', 'customer_id'], [[1, 1]])[1]);
  assert.ok(densities.compact.rowHeight < densities.comfortable.rowHeight);
});

test('the row-number gutter grows with the number of rows', () => {
  assert.ok(gutterWidth(9, 'dense') < 40);
  assert.ok(gutterWidth(1_000_000, 'dense') > gutterWidth(1000, 'dense'));
});

test('NULL and objects are measured, not crashed on', () => {
  assert.equal(measureText(null), 4);
  assert.equal(measureText(undefined), 4);
  assert.equal(measureText({ a: 1 }), '{"a":1}'.length);
  assert.doesNotThrow(() => autoColumnWidths(['a', 'b'], [[null, { x: 1 }]]));
});

test('XML is recognised by its column type or by its text', () => {
  assert.equal(isXmlColumn('XML', null), true);
  assert.equal(isXmlColumn('xml', null), true);
  assert.equal(isXmlColumn('NVARCHAR', '<?query -- WITH c AS (...) ?>'), true);
  assert.equal(isXmlColumn('NVARCHAR', '<root><a/></root>'), true);
  assert.equal(isXmlColumn('NVARCHAR', 'plain text'), false);
  assert.equal(isXmlColumn('NVARCHAR', '5 < 7'), false);
  assert.equal(isXmlColumn(undefined, null), false);
  assert.equal(isXmlColumn(undefined, 42), false);
});

test('XML is laid out one element per line without changing its text', () => {
  const out = formatXml('<root><a id="1">x</a><b/></root>');
  assert.deepEqual(out.split('\n'), ['<root>', '  <a id="1">', '    x', '  </a>', '  <b/>', '</root>']);
  // A declaration and a comment open nothing.
  assert.equal(formatXml('<?xml version="1.0"?><r/>').split('\n').length, 2);
  // The content itself is untouched: every tag that went in comes back out.
  const source = '<a><b attr="x &amp; y">text</b></a>';
  assert.equal(formatXml(source).replace(/\s+/g, ''), source.replace(/\s+/g, ''));
  assert.equal(formatXml(''), '');
  assert.equal(formatXml('   '), '');
});

test('a result small enough to draw scrolls pixel for pixel', () => {
  const window = gridWindow(10_000, 20, 600, 4_000, 16);
  assert.equal(window.scaled, false);
  assert.equal(window.start, 200 - 16);
  assert.equal(window.paddingTop, (200 - 16) * 20);
  // The spacers and the rendered rows together are the whole result.
  assert.equal(window.paddingTop + (window.end - window.start) * 20 + window.paddingBottom, 10_000 * 20);
});

test('the last row of a result taller than the browser will draw can be reached', () => {
  const rows = 1_000_000, rowHeight = 20, viewport = 600;
  const top = gridWindow(rows, rowHeight, viewport, 0, 16);
  assert.equal(top.scaled, true);
  assert.equal(top.start, 0, 'the top of the scrollbar is still the top of the result');

  // Scrolled as far as the browser lets the scrollbar go.
  const bottom = gridWindow(rows, rowHeight, viewport, maxScrollHeight - viewport, 16);
  assert.equal(bottom.end, rows, 'the last row is rendered, not left 161,000 rows away');

  // The spacers stay inside what a browser will actually draw.
  assert.ok(bottom.paddingTop + (bottom.end - bottom.start) * rowHeight + bottom.paddingBottom <= maxScrollHeight);
  assert.ok(top.paddingTop + (top.end - top.start) * rowHeight + top.paddingBottom <= maxScrollHeight);
});

test('scrolling a very tall result stays in step with the scrollbar', () => {
  const rows = 1_000_000, rowHeight = 20, viewport = 600;
  const maxTop = maxScrollHeight - viewport;
  let previous = -1;
  for (const fraction of [0, 0.1, 0.25, 0.5, 0.75, 0.9, 1]) {
    const window = gridWindow(rows, rowHeight, viewport, Math.round(maxTop * fraction), 16);
    assert.ok(window.start >= previous, 'scrolling down never goes back up');
    previous = window.start;
    assert.ok(window.end <= rows && window.start >= 0);
    // Halfway down the scrollbar is halfway through the rows.
    if (fraction === 0.5) assert.ok(Math.abs(window.start - rows / 2) < rows * 0.01, `half way showed row ${window.start}`);
  }
});

test('a result shorter than the viewport needs no spacers above it', () => {
  const window = gridWindow(3, 20, 600, 0, 16);
  assert.equal(window.start, 0);
  assert.equal(window.end, 3);
  assert.equal(window.paddingTop, 0);
});
