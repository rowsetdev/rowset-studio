/* global process, Buffer, setTimeout, console, fetch */
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

// Exercise the packaged Core and its real Redis driver without Docker or
// touching an installed workspace. The RESP fixture only supplies SCAN data;
// all guardrail decisions belong to Core, not the fixture.
const root = resolve(import.meta.dirname, "../..");
const directory = await mkdtemp(join(tmpdir(), "rowset-guardrails-"));
const sockets = new Set();
const commands = [];
const redis = createServer(socket => {
  sockets.add(socket);
  socket.on("close", () => sockets.delete(socket));
  socket.on("error", () => {});
  let buffer = Buffer.alloc(0);
  socket.on("data", chunk => {
    buffer = Buffer.concat([buffer, chunk]);
    while (buffer.length) {
      const first = buffer.indexOf("\r\n");
      if (first < 0) return;
      const count = Number(buffer.subarray(1, first).toString());
      let offset = first + 2;
      const args = [];
      for (let i = 0; i < count; i++) {
        const end = buffer.indexOf("\r\n", offset);
        if (end < 0) return;
        const length = Number(buffer.subarray(offset + 1, end).toString());
        if (buffer.length < end + 2 + length + 2) return;
        args.push(buffer.subarray(end + 2, end + 2 + length).toString());
        offset = end + 2 + length + 2;
      }
      buffer = buffer.subarray(offset);
      commands.push(args);
      switch (args[0].toUpperCase()) {
        case "HELLO": socket.write("%1\r\n+proto\r\n:3\r\n"); break;
        case "CLIENT": socket.write("-ERR unknown command\r\n"); break;
        case "TYPE": socket.write("+string\r\n"); break;
        case "TTL": socket.write(":-1\r\n"); break;
        case "GETRANGE": socket.write("+preview\r\n"); break;
        case "SCAN":
          if (args.includes("page:*")) {
            socket.write(args[1] === "0"
              ? "*2\r\n$20\r\n18446744073709551614\r\n*2\r\n+page:a\r\n+page:b\r\n"
              : "*2\r\n$1\r\n0\r\n*2\r\n+page:c\r\n+page:d\r\n");
            break;
          }
          socket.write("*2\r\n$1\r\n0\r\n*2\r\n$6\r\npublic\r\n$6\r\nsecret\r\n"); break;
        case "HGETALL": socket.write("%3\r\n+a\r\n+one\r\n+b\r\n+two\r\n+c\r\n+three\r\n"); break;
        case "SELECT": socket.write("+OK\r\n"); break;
        default: socket.write("-ERR unexpected fixture command\r\n");
      }
    }
  });
});
let desktop;
try {
  await new Promise(resolve => redis.listen(0, "127.0.0.1", resolve));
  desktop = spawn(process.env.ROWSET_E2E_BIN || join(root, "dists/local/rowset"), ["desktop"], {
    env: { ...process.env, ROWSET_DESKTOP_DIR: directory, ROWSET_SECRET_STORE: "file", ROWSET_DESKTOP_NO_BROWSER: "1", ROWSET_DETACHED: "1" },
    stdio: "ignore",
  });
  let state;
  for (let attempt = 0; attempt < 150; attempt++) {
    try { state = JSON.parse(await readFile(join(directory, "instance.json"), "utf8")); break; }
    catch { await new Promise(resolve => setTimeout(resolve, 100)); }
  }
  assert.ok(state?.port, "isolated Core did not start");
  const base = `http://127.0.0.1:${state.port}`;
  let token;
  async function request(path, body, expected = 200, method = "POST", authorization = token) {
    const response = await fetch(base + "/api" + path, {
      method,
      headers: { "content-type": "application/json", ...(authorization ? { authorization } : {}) },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const data = response.status === 204 ? undefined : await response.json();
    assert.equal(response.status, expected, `${method} ${path}: ${JSON.stringify(data)}`);
    return data;
  }
  const opened = await request("/local/open", undefined, 200, "POST", `Bearer ${state.key}`);
  const auth = await request("/auth/local", { ticket: opened.ticket });
  token = `Bearer ${auth.accessToken}`;
  const connection = (engine, database, port = 1) => request("/connections", { name: `${engine} fixture`, engine, host: "127.0.0.1", port, database, environment: "dev", tlsMode: "disable" }, 201);
  const database = join(directory, "fixture.sqlite");
  await writeFile(database, "");
  const sql = await connection("sqlite", database);
  const query = (text, expected = 200) => request(`/connections/${sql.id}/query`, { sql: text }, expected);
  await query("CREATE TABLE a(id INTEGER PRIMARY KEY, value INTEGER)");
  await query("INSERT INTO a VALUES (1, 0)");
  const blockDelete = await request("/policies/custom", { name: "Block deletes", kind: "deny_statement", config: "delete", connectionId: sql.id }, 201);
  await query("UPDATE a SET value=1 WHERE id=1; DELETE FROM a WHERE id=1", 403);
  assert.deepEqual((await query("SELECT value FROM a WHERE id=1")).rows, [[0]], "part of a refused script executed");
  await request(`/policies/custom/${blockDelete.id}`, undefined, 204, "DELETE");
  const rowCap = await request("/policies/custom", { name: "One result row", kind: "limit_rows", config: "1", connectionId: sql.id }, 201);
  const mixed = await query("UPDATE a SET value=2 WHERE id=1 RETURNING value; SELECT 1 AS n UNION ALL SELECT 2");
  assert.equal(mixed.rows.length, 1, "mixed script escaped its SELECT row cap");
  await request(`/policies/custom/${rowCap.id}`, undefined, 204, "DELETE");

  const keyConnection = await connection("redis", "0", redis.address().port);
  await request("/policies/custom", { name: "Hide secret", kind: "deny_table", config: "secret", connectionId: keyConnection.id }, 201);
  const command = (args, expected = 200) => request(`/connections/${keyConnection.id}/redis/command`, { args }, expected);
  const scanned = await command(["SCAN", "0", "COUNT", "10"]);
  assert.deepEqual(scanned.result, ["0", ["public"]], "raw SCAN disclosed a blocked key");
  await request("/policies/limit_rows", { enabled: true, value: "1", connectionId: keyConnection.id }, 200, "PATCH");
  const page = position => request('/connections/' + keyConnection.id + '/redis/scan', { pattern: "page:*", limit: 10, ...position });
  let position;
  for (const key of ["page:a", "page:b", "page:c", "page:d"]) {
    const result = await page(position);
    assert.deepEqual(result.entries.map(entry => entry.key), [key]);
    position = result.next;
    if (key === "page:b") assert.equal(position.resume, "18446744073709551614");
  }
  assert.equal(position, undefined);
  assert.ok(commands.some(args => args[1] === "18446744073709551614"));
  if (process.env.ROWSET_E2E_BROWSER === "1") {
    const { chromium } = await import("playwright-core");
    const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", headless: true });
    try {
      const ticket = await request("/local/open", undefined, 200, "POST", `Bearer ${state.key}`);
      const tab = await browser.newPage();
      tab.setDefaultTimeout(8000);
      await tab.goto(`${base}/connections?desktop=guardrails#local=${ticket.ticket}`);
      await tab.getByRole("row", { name: /redis fixture/ }).getByRole("button", { name: "Open" }).click();
      await tab.getByPlaceholder("*", { exact: true }).fill("page:*");
      await tab.getByRole("button", { name: "Scan", exact: true }).click();
      const next = tab.getByRole("button", { name: "Next page", exact: true });
      for (const key of ["page:a", "page:b", "page:c", "page:d"]) {
        await tab.locator("tbody td").getByText(key, { exact: true }).first().waitFor();
        if (key !== "page:d") await next.click();
      }
      await next.waitFor({ state: "hidden" });
      console.log("Redis browser pagination passed");
    } finally {
      await browser.close();
    }
  }
  const cappedScan = await command(["SCAN", "0", "COUNT", "10"]);
  assert.deepEqual(cappedScan.result, ["0", ["public"]], "a one-row cap broke the SCAN cursor envelope");
  assert.equal(cappedScan.truncated, true, "SCAN did not report omitted results");
  const cappedHash = await command(["HGETALL", "public"]);
  assert.deepEqual(cappedHash.result, { a: "one" }, "RESP3 map escaped the row cap");
  assert.equal(cappedHash.truncated, true, "hash did not report omitted results");
  await request("/policies/custom", { name: "Protect DB 1", kind: "deny_schema", config: "1", connectionId: keyConnection.id }, 201);
  await command(["COPY", "source", "target", "DB", "1"], 403);
  await request("/policies/deny_delete_without_where", { enabled: false, connectionId: keyConnection.id }, 200, "PATCH");
  await command(["FLUSHALL"], 403);
  assert.ok(!commands.some(args => ["COPY", "FLUSHALL"].includes(args[0].toUpperCase())), "a refused write reached Redis");

  const mongo = await connection("mongodb", "fixture");
  await request("/policies/deny_select_without_where", { enabled: true, connectionId: mongo.id }, 200, "PATCH");
  for (const path of ["aggregate", "explain"]) {
    await request(`/connections/${mongo.id}/documents/${path}`, { collection: "docs", pipeline: [{ $limit: 1 }] }, 403);
  }
  console.log("Guardrails E2E passed: atomic script refusal, mixed-script row cap, raw SCAN policy filtering/cursor, RESP3 map cap, COPY destination, FLUSHALL scope, aggregate/explain scope");
} finally {
  if (desktop && desktop.exitCode === null) {
    const exited = new Promise(resolve => desktop.once("exit", resolve));
    desktop.kill("SIGTERM");
    await exited;
  }
  for (const socket of sockets) socket.destroy();
  await new Promise(resolve => redis.close(resolve));
  await rm(directory, { recursive: true, force: true });
}
