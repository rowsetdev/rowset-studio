import { test } from 'node:test';
import assert from 'node:assert/strict';
import { resultJSON, resultCSV, resultTSV, resultMarkdown, resultInserts, insertTarget } from './resultExport.ts';
test('JSON export preserves duplicate labels and exact numeric strings', () => {
  const result={columns:['id','id'],rows:[['9007199254740993',2]]};
  assert.deepEqual(JSON.parse(resultJSON(result)),result);
});
test('CSV escapes carriage returns, quotes and spreadsheet formula text', () => {
  assert.equal(resultCSV({columns:['a'],rows:[['x\ry'],['=1+1'],[-12],['"']]}), 'a\r\n"x\ry"\r\n\'=1+1\r\n-12\r\n""""');
});

test('TSV pastes as cells: tabs, newlines and quotes are quoted, formulas escaped, NULL empty', () => {
  assert.equal(resultTSV({columns:['a','b'],rows:[['x\ty','line\nbreak'],['=SUM(A1)',null],[3,{k:1}]]}), 'a\tb\n"x\ty"\t"line\nbreak"\n\'=SUM(A1)\t\n3\t"{""k"":1}"');
});
test('Markdown escapes pipes and backslashes and shows NULL', () => {
  assert.equal(resultMarkdown({columns:['name','note'],rows:[['a|b','c\\d'],[null,'x\ny']]}), '| name | note |\n| --- | --- |\n| a\\|b | c\\\\d |\n| NULL | x<br>y |');
});
test('INSERTs target the one origin table, or a placeholder for joins', () => {
  const origins=[{schema:'public',table:'users',column:'id'},{schema:'public',table:'users',column:'full name'}];
  const single={columns:['id','name'],columnTypes:['int4','text'],columnOrigins:origins,rows:[[1,"O'Brien"],[2,null]]};
  assert.deepEqual(insertTarget(single),{schema:'public',table:'users'});
  assert.equal(resultInserts('postgres',single), 'INSERT INTO "public"."users" ("id", "full name") VALUES (1, \'O\'\'Brien\');\nINSERT INTO "public"."users" ("id", "full name") VALUES (2, NULL);');
  const joined={...single,columnOrigins:[origins[0],{schema:'public',table:'orders',column:'id'}]};
  assert.equal(insertTarget(joined),null);
  assert.equal(resultInserts('sqlserver',{...joined,rows:[[1,'é']]}), 'INSERT INTO [my_table] ([id], [name]) VALUES (1, N\'é\');');
  assert.equal(insertTarget({columns:['a'],rows:[]}),null);
});
