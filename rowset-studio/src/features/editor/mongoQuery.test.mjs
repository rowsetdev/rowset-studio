import test from 'node:test';
import assert from 'node:assert/strict';
import { mongoQuery, mongoRequest, formatMongoQuery, mongoShellToRequest, isMongoShellQuery, mongoShellToParts, mongoPartsToShell, mongoRequestToParts, mongoSourceToParts, isMongoAggregateQuery, mongoAggregateRequest, mongoAggregateRequestToParts, mongoAggregateSourceToParts, isMongoUpdateQuery, mongoUpdateRequest, isMongoDeleteQuery, mongoDeleteRequest, isMongoCollectionDDL, mongoCollectionDDLRequest, expandMongoShellAlias, isMongoInsertQuery, mongoInsertRequest } from './mongoQuery.ts';
test('MongoDB request and formatting preserve raw integers and decimals', () => {
  const source = '{"collection":"items","filter":{"count":9007199254740993,"n":1.12345678901234567890,"text":"a, {b}: c"},"sort":{},"limit":100}';
  assert(mongoRequest(source,'test').includes('9007199254740993'));
  assert(mongoRequest(source,'test').includes('1.12345678901234567890'));
  const formatted = formatMongoQuery(source);
  assert(formatted.includes('9007199254740993'));
  assert(formatted.includes('1.12345678901234567890'));
  assert.deepEqual(JSON.parse(formatted),JSON.parse(source));
  assert.equal(JSON.parse(mongoRequest(mongoQuery('items'),'test')).database,'test');
});
test('MongoDB invalid queries fail locally instead of silently dropping options', () => {
  for (const source of ['[]','{}','{"collection":"items","pipeline":[]}','{"collection":"items","filter":[]}','{"collection":"items","limit":-1}','{"collection":"items","database":"other"}']) assert.throws(()=>mongoRequest(source,'test'));
});
test('MongoDB shell syntax db.collection.find(...) translates to the request JSON', () => {
  assert.equal(isMongoShellQuery('db.customers.find({})'), true);
  assert.equal(isMongoShellQuery('{"collection":"customers"}'), false);
  assert.deepEqual(JSON.parse(mongoShellToRequest('db.customers.find({})')), { collection: 'customers', filter: {}, sort: {}, limit: 100 });
  assert.deepEqual(JSON.parse(mongoShellToRequest('db.customers.find({"age":{"$gt":21}}).sort({"age":-1}).limit(10)')), { collection: 'customers', filter: { age: { $gt: 21 } }, sort: { age: -1 }, limit: 10 });
  const request = JSON.parse(mongoRequest('db.customers.find({"name":"a, {b}"})', 'test'));
  assert.equal(request.collection, 'customers');
  assert.equal(request.database, 'test');
  assert.deepEqual(JSON.parse(mongoShellToRequest('db.customers.find({}, {"name":1})')), { collection: 'customers', filter: {}, sort: {}, limit: 100, project: { name: 1 } });
  assert.deepEqual(JSON.parse(mongoShellToRequest('db.customers.find({}).skip(5)')), { collection: 'customers', filter: {}, sort: {}, limit: 100, skip: 5 });
  assert.throws(() => mongoShellToRequest('not a query'));
});
test('the query bar round-trips through shell syntax, project, skip and max time included', () => {
  const parts = mongoShellToParts('db.customers.find({"age":{"$gt":21}}, {"name":1}).sort({"age":-1}).skip(5).limit(10).maxTimeMS(2000)');
  assert.deepEqual(parts, { collection: 'customers', filter: '{"age":{"$gt":21}}', project: '{"name":1}', sort: '{"age":-1}', skip: '5', limit: '10', maxTimeMs: '2000' });
  assert.equal(mongoPartsToShell(parts), 'db.customers.find({"age":{"$gt":21}}, {"name":1}).sort({"age":-1}).skip(5).limit(10).maxTimeMS(2000)');
  assert.equal(mongoPartsToShell({ collection: 'orders', filter: '{}', project: '{}', sort: '{}', skip: '0', limit: '100', maxTimeMs: '0' }), 'db.orders.find({})');
  const request = JSON.parse(mongoRequest(mongoPartsToShell(parts), 'test'));
  assert.equal(request.skip, 5);
  assert.equal(request.maxTimeMs, 2000);
  assert.deepEqual(request.project, { name: 1 });
});
test('the query bar also parses the raw request JSON saved in Activity/History, digits intact', () => {
  const saved = '{"database":"rowset_demo","collection":"customers","filter":{},"project":{"status":1,"name":1},"sort":{},"skip":1,"limit":3,"maxTimeMs":5000}';
  const parts = mongoRequestToParts(saved);
  assert.deepEqual(parts, { collection: 'customers', filter: '{}', project: '{"status":1,"name":1}', sort: '{}', skip: '1', limit: '3', maxTimeMs: '5000' });
  assert.deepEqual(mongoSourceToParts(saved), parts);
  assert.deepEqual(mongoSourceToParts('db.customers.find({})'), mongoShellToParts('db.customers.find({})'));
  const big = '{"collection":"items","filter":{"id":9007199254740993},"limit":10}';
  assert.equal(mongoRequestToParts(big).filter, '{"id":9007199254740993}');
  assert.throws(() => mongoRequestToParts('{"filter":{}}'));
});
test('a find() saved with maxTimeMs:0 (the backend "no limit" sentinel) reopens instead of erroring', () => {
  // Reproduces a real bug: the raw request Activity/History save always
  // includes maxTimeMs, and the backend's own zero-value for "unset" was
  // being rejected as out of range on reopen.
  const saved = '{"database":"rowset_ui_check","collection":"ui_probe3","filter":{},"project":null,"sort":{},"skip":0,"limit":100,"maxTimeMs":0}';
  assert.equal(JSON.parse(mongoRequest(saved, 'rowset_ui_check')).maxTimeMs, 0);
});
test('aggregate() reopens from its raw request JSON the same way find() does', () => {
  const saved = '{"database":"rowset_ui_check","collection":"orders","pipeline":[{"$match":{"status":"paid"}}],"maxTimeMs":0,"limit":100}';
  assert.equal(isMongoAggregateQuery(saved), true);
  assert.equal(isMongoAggregateQuery('{"collection":"items","filter":{}}'), false);
  const request = JSON.parse(mongoAggregateRequest(saved, 'rowset_ui_check'));
  assert.equal(request.collection, 'orders');
  assert.equal(request.maxTimeMs, 0);
  assert.deepEqual(request.pipeline, [{ $match: { status: 'paid' } }]);
  const parts = mongoAggregateRequestToParts(saved);
  assert.equal(parts.collection, 'orders');
  assert.deepEqual(mongoAggregateSourceToParts(saved), parts);
  assert.throws(() => mongoAggregateRequest('{"collection":"items","pipeline":[],"unknownField":1}', 'test'));
});
test('updateOne() shell syntax and the raw request object both run from the editor, backup coming from the toolbar not the source', () => {
  assert.equal(isMongoUpdateQuery('db.customers.updateOne({"id":1}, {"$set":{"x":1}})'), true);
  assert.equal(isMongoUpdateQuery('{"collection":"customers","filter":{},"update":{"$set":{"x":1}}}'), true);
  assert.equal(isMongoUpdateQuery('{"collection":"customers","filter":{}}'), false);
  assert.equal(isMongoUpdateQuery('db.customers.find({})'), false);
  const fromShell = JSON.parse(mongoUpdateRequest('db.customers.updateOne({"id":1}, {"$set":{"x":1}})', 'test', true));
  assert.deepEqual(fromShell, { collection: 'customers', filter: { id: 1 }, update: { $set: { x: 1 } }, backup: true, database: 'test' });
  const fromRaw = JSON.parse(mongoUpdateRequest('{"collection":"customers","filter":{"id":1},"update":{"$set":{"x":1}},"backup":false}', 'test', true));
  assert.equal(fromRaw.backup, true, 'the toolbar backup flag overrides whatever the saved request said');
  assert.throws(() => mongoUpdateRequest('{"collection":"customers","filter":{}}', 'test', false), /update/);
  assert.throws(() => mongoUpdateRequest('{"collection":"customers","filter":{},"update":{},"unknownField":1}', 'test', false));
});
test('deleteOne() shell syntax and the raw request object (marked "delete":true) both run from the editor', () => {
  assert.equal(isMongoDeleteQuery('db.customers.deleteOne({"id":1})'), true);
  assert.equal(isMongoDeleteQuery('{"collection":"customers","filter":{"id":1},"delete":true}'), true);
  assert.equal(isMongoDeleteQuery('{"collection":"customers","filter":{"id":1}}'), false, 'a bare filter is ambiguous with find() and must not be treated as a delete');
  assert.equal(isMongoDeleteQuery('db.customers.find({})'), false);
  const fromShell = JSON.parse(mongoDeleteRequest('db.customers.deleteOne({"id":1})', 'test', true));
  assert.deepEqual(fromShell, { collection: 'customers', filter: { id: 1 }, backup: true, database: 'test' });
  const fromRaw = JSON.parse(mongoDeleteRequest('{"collection":"customers","filter":{"id":1},"delete":true}', 'test', false));
  assert.deepEqual(fromRaw, { collection: 'customers', filter: { id: 1 }, backup: false, database: 'test' });
  assert.throws(() => mongoDeleteRequest('{"collection":"customers","filter":{"id":1},"delete":true,"unknownField":1}', 'test', false));
});

test('a shell filter written with unquoted names says what to change', () => {
  assert.throws(
    () => mongoRequest('db.orders.find({status:"paid"})', 'shop'),
    /field names and text need double quotes/,
  );
  assert.throws(
    () => mongoAggregateRequest("db.orders.aggregate([{$group:{_id:'$status'}}])", 'shop'),
    /field names and text need double quotes/,
  );
  // The quoted form still goes through untouched.
  assert.equal(
    mongoRequest('db.orders.find({"status":"paid"})', 'shop'),
    '{"collection":"orders","filter":{"status":"paid"},"sort":{},"limit":100,"database":"shop"}',
  );
})

test('updateMany and deleteMany change every matching document', () => {
  assert.ok(isMongoUpdateQuery('db.orders.updateMany({"status":"new"}, {"$set":{"status":"old"}})'));
  assert.deepEqual(JSON.parse(mongoUpdateRequest('db.orders.updateMany({"status":"new"}, {"$set":{"status":"old"}})', 'shop', true)), { collection: 'orders', filter: { status: 'new' }, update: { $set: { status: 'old' } }, many: true, backup: true, database: 'shop' });
  assert.equal(JSON.parse(mongoUpdateRequest('db.orders.updateOne({"id":1}, {"$set":{"x":1}})', 'shop', false)).many, undefined);
  assert.ok(isMongoDeleteQuery('db.orders.deleteMany({"status":"old"})'));
  assert.deepEqual(JSON.parse(mongoDeleteRequest('db.orders.deleteMany({"status":"old"})', 'shop', false)), { collection: 'orders', filter: { status: 'old' }, many: true, backup: false, database: 'shop' });
  assert.equal(JSON.parse(mongoDeleteRequest('{"collection":"orders","filter":{"a":1},"delete":true,"many":false}', 'shop', false)).many, undefined);
  assert.throws(() => mongoDeleteRequest('{"collection":"orders","filter":{"a":1},"delete":true,"many":"yes"}', 'shop', false), /many must be/);
});

test("Index and collection DDL reads as a /documents/ddl request", () => {
  assert.ok(isMongoCollectionDDL('db.users.createIndex({"email": 1})'));
  assert.ok(!isMongoCollectionDDL('db.users.find({})'));
  assert.equal(mongoCollectionDDLRequest('db.users.createIndex({"b": 1, "a": -1}, {"unique": true});', "app"), '{"database":"app","operation":"createIndex","collection":"users","keys":{"b": 1, "a": -1},"options":{"unique":true}}');
  assert.deepEqual(JSON.parse(mongoCollectionDDLRequest('db.users.dropIndex("email_1")', "app")), { database: "app", operation: "dropIndex", collection: "users", name: "email_1" });
  assert.deepEqual(JSON.parse(mongoCollectionDDLRequest("db.users.drop()", "app")), { database: "app", operation: "drop", collection: "users" });
  assert.deepEqual(JSON.parse(mongoCollectionDDLRequest('db.createCollection("logs")', "app")), { database: "app", operation: "createCollection", collection: "logs" });
  assert.throws(() => mongoCollectionDDLRequest("db.users.dropIndex()", "app"), /index name/);
  assert.throws(() => mongoCollectionDDLRequest("db.users.drop(1)", "app"), /no arguments/);
});

test("findOne, countDocuments, estimatedDocumentCount and distinct run as the shell runs them", () => {
  assert.deepEqual(expandMongoShellAlias('db.orders.findOne({"_id": 1})'), { source: 'db.orders.find({"_id": 1}).limit(1)' });
  assert.deepEqual(expandMongoShellAlias("db.orders.findOne()"), { source: "db.orders.find({}).limit(1)" });
  const count = expandMongoShellAlias('db.orders.countDocuments({"status": "paid"})');
  assert.equal(count.source, 'db.orders.aggregate([{"$match": {"status": "paid"}}, {"$count": "count"}])');
  assert.deepEqual(count.emptyAs, { count: 0 });
  assert.match(expandMongoShellAlias("db.orders.estimatedDocumentCount()").source, /\{"\$match": \{\}\}, \{"\$count": "count"\}/);
  const distinct = expandMongoShellAlias('db.orders.distinct("status", {"qty": {"$gt": 1}})');
  assert.equal(distinct.source, 'db.orders.aggregate([{"$match": {"qty": {"$gt": 1}}}, {"$group": {"_id": null, "values": {"$addToSet": "$status"}}}, {"$project": {"_id": 0, "values": 1}}])');
  assert.deepEqual(distinct.emptyAs, { values: [] });
  // Each expansion is a query the existing request builders accept.
  for (const query of ['db.orders.findOne({"_id": 1})', 'db.orders.countDocuments({"a": 1})', 'db.orders.distinct("a")']) {
    const { source } = expandMongoShellAlias(query);
    assert.doesNotThrow(() => (isMongoAggregateQuery(source) ? mongoAggregateRequest(source, "shop") : mongoRequest(source, "shop")), query);
  }
  const plain = 'db.orders.find({"a": 1}).limit(5)';
  assert.deepEqual(expandMongoShellAlias(plain), { source: plain });
  assert.throws(() => expandMongoShellAlias('db.orders.distinct("$status")'), /field name/);
  assert.throws(() => expandMongoShellAlias("db.orders.mapReduce(1, 2)"), /mapReduce\(\) is not run by the editor\. It runs find\(\)/);
  assert.throws(() => expandMongoShellAlias("db.orders.countDocuments({}).limit(1)"), /Unsupported query syntax/);
});

test("insertOne and insertMany keep their document text", () => {
  assert.ok(isMongoInsertQuery('db.orders.insertOne({"a": 1})'));
  assert.ok(!isMongoInsertQuery('db.orders.find({"a": 1})'));
  assert.deepEqual(mongoInsertRequest('db.orders.insertOne({"n": 9007199254740993})', "shop"), { many: false, body: '{"collection":"orders","document":{"n": 9007199254740993},"database":"shop"}' });
  assert.deepEqual(mongoInsertRequest('db.orders.insertMany([{"a": 1}, {"a": 2}]);', "shop", true), { many: true, body: '{"collection":"orders","documents":[{"a": 1}, {"a": 2}]}' });
  assert.throws(() => mongoInsertRequest("db.orders.insertMany([])", "shop"), /non-empty array/);
  assert.throws(() => mongoInsertRequest("db.orders.insertOne([1])", "shop"), /one document/);
  assert.throws(() => mongoInsertRequest("db.orders.insertOne({a: 1})", "shop"), /double quotes/);
});
