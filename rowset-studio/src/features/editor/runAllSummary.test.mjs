import test from 'node:test';
import assert from 'node:assert/strict';
import { runAllSummary } from './runAllSummary.ts';

test('a full run names no stopping point', () => {
  assert.equal(runAllSummary(3, 3, 0), '3 of 3 statement(s) succeeded.');
});

test('a failed statement is the one named', () => {
  assert.equal(runAllSummary(1, 3, 2), '1 of 3 statement(s) succeeded; stopped at statement 2.');
});

test('a cancelled run names the statement that did not run, not the last finished one', () => {
  assert.equal(runAllSummary(2, 4, 3), '2 of 4 statement(s) succeeded; stopped at statement 3.');
});
