import assert from "node:assert/strict";
import test from "node:test";
import { elasticsearchReplyRows, parseElasticsearchRequest } from "./elasticsearchRequest.ts";

test("A Dev Tools request reads its method, path and body", () => {
  assert.deepEqual(parseElasticsearchRequest('get /orders/_search\n{"query":{"match_all":{}}}'), { method: "GET", path: "/orders/_search", body: { query: { match_all: {} } } });
  assert.deepEqual(parseElasticsearchRequest("DELETE /orders/_doc/7"), { method: "DELETE", path: "/orders/_doc/7" });
  assert.deepEqual(parseElasticsearchRequest('POST /_bulk\n{"index":{"_index":"o"}}\n{"a":1}'), { method: "POST", path: "/_bulk", text: '{"index":{"_index":"o"}}\n{"a":1}\n' });
  assert.equal(parseElasticsearchRequest('{"index":"orders"}'), null);
});

test("Hits show as rows of _id and fields; other replies as one value", () => {
  assert.deepEqual(elasticsearchReplyRows({ hits: { hits: [{ _id: "1", _source: { name: "lamp" } }, { _id: "2", _source: { qty: 2 } }] } }), { columns: ["_id", "name", "qty"], rows: [["1", "lamp", null], ["2", null, 2]] });
  assert.deepEqual(elasticsearchReplyRows({ acknowledged: true }), { columns: ["result"], columnTypes: ["JSON"], rows: [[{ acknowledged: true }]] });
  assert.deepEqual(elasticsearchReplyRows(undefined, "index docs.count\n"), { columns: ["result"], rows: [["index docs.count\n"]] });
});
