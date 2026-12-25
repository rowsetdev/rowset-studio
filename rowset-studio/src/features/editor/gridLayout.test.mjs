import test from 'node:test';
import assert from 'node:assert/strict';
import { autoColumnWidths, cellWidth, densities, formatXml, gridWindow, gutterWidth, isXmlColumn, maxColumnWidth, maxOnlyColumnWidth, maxScrollHeight, minColumnWidth, widestCells } from './gridLayout.ts';

// Characters of different widths, as in a real font.
const font = (text, size, weight = 400) => [...text].reduce((total, character) => total + size * (/[WM]/.test(character) ? 1 : /[0-9kB]/.test(character) ? 0.65 : 0.5) * (weight === 500 ? 1.05 : 1), 0);
const layout = (columns, rows, types = [], density = 'compact', marks = []) =>
  autoColumnWidths(columns, widestCells(rows, columns.map(() => 0), (value, index) => cellWidth(value, types[index], density, false, font)), types, density, marks, font);

test('a column is only as wide as what it holds', () => {
  const [id, session, login] = layout(['id', 'session_id', 'login_name'], [[1, 220, 'NT AUTHORITY\\NETWORK SERVICE'], [2, 1096, 'app_event']]);
  assert.ok(id < 80, `id column ${id}`);
  assert.ok(session < 100, `session_id column ${session}`);
  assert.ok(login > session, 'a long value gets more room than a short one');
  for (const width of [id, session, login]) assert.ok(width >= minColumnWidth && width <= maxColumnWidth, `width ${width} out of range`);
});

test('no value that fits is cut, whatever its characters or its row', () => {
  // "Database sizes": 7590 kB was cut while 7633 kB was not.
  const sizes = ['7633 kB', '7862 kB', '7590 kB', '7670 kB'];
  const wide = Array.from({ length: 9000 }, (_, index) => [index === 7311 ? 'WWMMWWMMWW' : 'iiiiiiiiii', 1]);
  for (const density of ['compact', 'default', 'roomy']) {
    const { fontSize, padding } = densities[density];
    const [size] = layout(['s', 'x'], sizes.map(value => [value, 1]), [], density);
    for (const value of sizes) assert.ok(size >= font(value, fontSize) + padding + 1, `${density} ${value}: ${size}`);
    assert.ok(layout(['s', 'x'], wide, [], density)[0] >= font('WWMMWWMMWW', fontSize) + padding + 1, `${density}: one wide value in row 7,312`);
  }
});

test('one very long value cannot push the other columns off screen', () => {
  assert.equal(layout(['x', 'id'], [['y'.repeat(100000), 1]])[0], maxColumnWidth);
  // Alone, it has no other column to push away.
  assert.equal(layout(['x'], [['y'.repeat(100000)]])[0], maxOnlyColumnWidth);
});

test('rows that stream in are measured once and never narrow a column', () => {
  const rows = [['a long first value'], ['b']];
  let calls = 0;
  const width = value => { calls++; return value.length; };
  const widest = widestCells(rows, [0], width);
  rows.push(['c'], ['an even longer value here']);
  assert.deepEqual(widestCells(rows, widest, width, 2), ['an even longer value here'.length]);
  assert.equal(calls, 4);
});

test('every density gives the whole header line its room', () => {
  for (const density of ['compact', 'default', 'roomy']) {
    const [name, key] = layout(['name', 'id'], [['Ada', 1]], ['text', 'integer'], density, [0, 1]);
    const { fontSize, padding } = densities[density];
    assert.ok(name >= font('name', fontSize, 500) + font('text', 9.5) + padding + 1 + 12 + 11, `${density} name ${name}`);
    assert.ok(key >= font('id', fontSize, 500) + font('integer', 9.5) + 27 + padding + 1 + 12 + 11, `${density} id ${key}`);
  }
  // A long name is not cut at the width long values are.
  assert.ok(layout(['n'.repeat(60), 'id'], [])[0] > maxColumnWidth);
});

test('the row-number gutter grows with the number of rows', () => {
  assert.ok(gutterWidth(9, 'compact') < 40);
  assert.ok(gutterWidth(1_000_000, 'compact') > gutterWidth(1000, 'compact'));
});

test('NULL, empty text and objects are measured as they are shown', () => {
  assert.ok(cellWidth(null, undefined, 'compact', false, font) > font('NULL', 11));
  assert.ok(cellWidth('', undefined, 'compact', false, font) > font('empty', 11));
  assert.ok(cellWidth({ a: 1 }, undefined, 'compact', false, font) > font('{"a":1}', 11));
  assert.ok(cellWidth(1234567, 'INT', 'compact', true, font) > cellWidth(1234567, 'INT', 'compact', false, font));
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
