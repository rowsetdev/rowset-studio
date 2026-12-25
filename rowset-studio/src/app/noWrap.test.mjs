import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join, resolve } from 'node:path';

// Text in Studio stays on one line; e2e/no-wrap.mjs checks the open screens.
const root = resolve(import.meta.dirname, '..') + '/';
const files = directory => readdirSync(directory, { withFileTypes: true }).flatMap(entry => entry.isDirectory() ? files(join(directory, entry.name)) : [join(directory, entry.name)]);

test('no style lets text wrap', () => {
  const wraps = /whitespace-(?:normal|pre-wrap|pre-line|break-spaces)|\bbreak-(?:words|all|keep)\b|\btext-(?:wrap|balance|pretty)\b|\bline-clamp|white-space(?:-collapse)?:\s*(?:normal|pre-wrap|pre-line|break-spaces)|whiteSpace:|word-break:|overflow-wrap:|wordWrap/;
  const found = files(root).filter(path => /\.(?:tsx?|css)$/.test(path)).flatMap(path => readFileSync(path, 'utf8').split('\n').flatMap((line, index) => wraps.test(line) ? [`${path.slice(root.length)}:${index + 1}`] : []));
  assert.deepEqual(found, []);
  assert.match(readFileSync(join(root, 'index.css'), 'utf8'), /html \{\s*white-space: nowrap;/);
});
