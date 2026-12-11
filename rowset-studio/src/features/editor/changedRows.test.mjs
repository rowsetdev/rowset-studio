import test from 'node:test';
import assert from 'node:assert/strict';
import { changedRowsNote } from './changedRows.ts';

test('an UPDATE that changed nothing on MySQL explains the count', () => {
  const note = changedRowsNote('mysql', 'UPDATE orders SET status = "paid" WHERE id < 500', 0);
  assert.match(note, /changed, not the rows it matched/);
  assert.equal(changedRowsNote('mariadb', '  update orders set n = 1', 0), note);
  // A comment before the statement does not hide it.
  assert.equal(changedRowsNote('mysql', '-- fix the backlog\nUPDATE orders SET n = 1', 0), note);
})

test('the note is left out where it would not be true', () => {
  assert.equal(changedRowsNote('mysql', 'UPDATE orders SET n = 1', 7), '');
  assert.equal(changedRowsNote('postgres', 'UPDATE orders SET n = 1', 0), '');
  assert.equal(changedRowsNote('mysql', 'DELETE FROM orders WHERE id = 1', 0), '');
  assert.equal(changedRowsNote('mysql', 'SELECT * FROM updates', 0), '');
  assert.equal(changedRowsNote(undefined, 'UPDATE orders SET n = 1', 0), '');
})
