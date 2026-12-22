import assert from "node:assert/strict";
import test from "node:test";
import { diagnosticSnippets } from "./diagnostics.ts";
import { parameterNames } from "./queryParameters.ts";

test("Each SQL server engine has sessions, blocking and table-size queries", () => {
  for (const engine of ["postgres", "mysql", "mariadb", "sqlserver", "mssql"]) {
    const names = diagnosticSnippets(engine).map((snippet) => snippet.name);
    for (const expected of ["Sessions and running queries", "Blocked and blocking sessions", "Largest tables", "End a session"]) {
      assert.ok(names.includes(expected), `${engine} lacks ${expected}`);
    }
  }
  assert.deepEqual(diagnosticSnippets("mongodb"), []);
  assert.deepEqual(diagnosticSnippets(undefined), []);
});

test("Cancelling or ending a session asks for the session id as a parameter", () => {
  for (const engine of ["postgres", "mysql", "mariadb", "sqlserver"]) {
    for (const snippet of diagnosticSnippets(engine).filter((item) => /Cancel|End/.test(item.name))) {
      assert.equal(parameterNames(snippet.sql, engine).length, 1, `${engine}: ${snippet.name}`);
    }
    for (const snippet of diagnosticSnippets(engine).filter((item) => !/Cancel|End/.test(item.name))) {
      assert.deepEqual(parameterNames(snippet.sql, engine), [], `${engine}: ${snippet.name} should run as is`);
    }
  }
});
