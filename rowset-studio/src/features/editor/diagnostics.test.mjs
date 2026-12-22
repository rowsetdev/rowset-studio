import assert from "node:assert/strict";
import test from "node:test";
import { diagnosticSnippets } from "./diagnostics.ts";
import { parameterNames } from "./queryParameters.ts";
import { parseElasticsearchRequest } from "./elasticsearchRequest.ts";
import { isRedisCommand } from "./redisCommand.ts";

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

test("Elasticsearch diagnostics are Dev Tools GET requests", () => {
  const snippets = diagnosticSnippets("elasticsearch");
  assert.ok(snippets.length >= 4);
  for (const snippet of snippets) {
    const request = parseElasticsearchRequest(snippet.sql);
    assert.equal(request?.method, "GET", snippet.name);
    assert.match(request?.path ?? "", /^\/_/, snippet.name);
  }
});

test("SQL server engines list roles or accounts and their privileges", () => {
  for (const [engine, names] of Object.entries({
    postgres: ["Roles and attributes", "Table privileges"],
    mysql: ["Accounts and global privileges", "Database privileges"],
    mariadb: ["Accounts and global privileges", "Database privileges"],
    sqlserver: ["Logins and server roles", "Database users and roles"],
    clickhouse: ["Users and grants"],
  })) {
    const listed = diagnosticSnippets(engine).map((item) => item.name);
    for (const name of names) assert.ok(listed.includes(name), `${engine}: ${name}`);
  }
});

test("SQL server engines show their slowest statements and sizes, without duplicate names", () => {
  const expected = {
    postgres: ["Slowest statements", "Database sizes", "Settings changed from defaults", "Long-running and idle transactions"],
    mysql: ["Slowest statements", "Database sizes", "Connections, threads and buffer pool"],
    mariadb: ["Slowest statements", "Database sizes", "Connections, threads and buffer pool"],
    sqlserver: ["Top queries by CPU", "Missing index suggestions", "Wait statistics", "Database sizes"],
    clickhouse: ["Slowest recent queries", "Merges and mutations in progress", "Disk usage"],
  };
  for (const [engine, names] of Object.entries(expected)) {
    const listed = diagnosticSnippets(engine).map((snippet) => snippet.name);
    for (const name of names) assert.ok(listed.includes(name), `${engine} lacks ${name}`);
    assert.equal(new Set(listed).size, listed.length, `${engine} repeats a name`);
  }
  // MariaDB keeps global_status in performance_schema only when that is on.
  const status = diagnosticSnippets("mariadb").find((snippet) => snippet.name === "Connections, threads and buffer pool");
  assert.match(status.sql, /information_schema\.GLOBAL_STATUS/);
});

test("Redis and Valkey diagnostics are read-only commands", () => {
  for (const engine of ["redis", "valkey"]) {
    const snippets = diagnosticSnippets(engine);
    assert.ok(snippets.length >= 5, engine);
    for (const snippet of snippets) {
      assert.ok(isRedisCommand(snippet.sql), snippet.name);
      assert.match(snippet.sql, /^(INFO|MEMORY STATS|SLOWLOG GET|CLIENT LIST|LATENCY LATEST)\b/, snippet.name);
    }
  }
});
