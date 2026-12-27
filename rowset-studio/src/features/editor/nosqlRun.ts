import { api } from "../../lib/api";
import { expandMongoShellAlias, mongoAggregateRequest, mongoCollectionDDLRequest, mongoDeleteRequest, mongoInsertRequest, mongoRequest, mongoUpdateRequest, isMongoAggregateQuery, isMongoCollectionDDL, isMongoDeleteQuery, isMongoInsertQuery, isMongoUpdateQuery } from "./mongoQuery";
import { mongoDelete, mongoTxnDelete, mongoTxnUpdate, mongoUpdate, type RedisPosition, type PlanResult, type QueryResult } from "./api";
import { elasticsearchReplyRows, parseElasticsearchRequest } from "./elasticsearchRequest";
import { isRedisCommand, redisCommandArgs, redisKeyListing, redisReplyRows } from "./redisCommand";

// Running a query against a document, key-value or CQL engine is not one
// request like SQL is: each engine has its own endpoints, and the response
// has to be shaped into the QueryResult every result view expects.
export interface NoSqlRun {
  connectionId: string;
  /** The query as typed: shell syntax for MongoDB, JSON for the others. */
  source: string;
  /** Database, keyspace or Redis index, as the engine calls it. */
  database: string;
  backup: boolean;
  signal?: AbortSignal;
  /** An open MongoDB transaction, for writes that belong inside it. */
  txnId?: string;
}

interface BackupFields {
  backup?: { id: string; rows: number };
  backupSkipped?: string;
}

export function backupNotice(result: BackupFields): string | undefined {
  if (result.backup) return `Backed up ${result.backup.rows} document(s); restore from Activity → Row backups.`;
  if (result.backupSkipped) return `No backup was taken: ${result.backupSkipped}.`;
  return undefined;
}

export async function runMongo({ connectionId, source: typed, database, backup, signal, txnId }: NoSqlRun): Promise<QueryResult> {
  const { source, emptyAs } = expandMongoShellAlias(typed);
  if (isMongoInsertQuery(source)) {
    const { many, body } = mongoInsertRequest(source, database, !!txnId);
    if (many && txnId) throw new Error("insertMany runs outside a transaction; insert documents one by one with insertOne, or commit or roll back first.");
    const path = txnId ? `/connections/${connectionId}/documents/txn/${txnId}/insert` : `/connections/${connectionId}/documents/${many ? "insertMany" : "insert"}`;
    const response = await api<{ id?: unknown; ids?: unknown[]; durationMs: number }>(path, { method: "POST", signal, body });
    const ids = many ? response.ids ?? [] : [response.id];
    return { columns: ["insertedId"], columnTypes: ["BSON"], rows: ids.map(id => [id]), rowCount: ids.length, durationMs: response.durationMs };
  }
  if (isMongoCollectionDDL(source)) {
    if (txnId) throw new Error("Index and collection changes run outside a transaction; commit or roll back first.");
    const response = await api<{ result: unknown; durationMs: number }>(`/connections/${connectionId}/documents/ddl`, { method: "POST", signal, body: mongoCollectionDDLRequest(source, database) });
    return { columns: ["result"], rows: [[response.result]], rowCount: 1, durationMs: response.durationMs };
  }
  const aggregate = isMongoAggregateQuery(source);
  if (!aggregate && isMongoUpdateQuery(source)) {
    const request = JSON.parse(mongoUpdateRequest(source, database, backup)) as { collection: string; filter: unknown; update: unknown; backup: boolean; database: string };
    const response = txnId
      ? await mongoTxnUpdate(connectionId, txnId, { collection: request.collection, filter: request.filter, update: request.update, backup: request.backup })
      : await mongoUpdate(connectionId, request);
    return { columns: ["matchedCount", "modifiedCount"], rows: [[response.matchedCount, response.modifiedCount]], rowCount: 1, durationMs: response.durationMs, policyNotice: backupNotice(response) };
  }
  if (!aggregate && isMongoDeleteQuery(source)) {
    const request = JSON.parse(mongoDeleteRequest(source, database, backup)) as { collection: string; filter: unknown; backup: boolean; database: string };
    const response = txnId
      ? await mongoTxnDelete(connectionId, txnId, { collection: request.collection, filter: request.filter, backup: request.backup })
      : await mongoDelete(connectionId, request);
    return { columns: ["deletedCount"], rows: [[response.deletedCount]], rowCount: 1, durationMs: response.durationMs, policyNotice: backupNotice(response) };
  }
  const path = aggregate ? "aggregate" : "find";
  const body = aggregate ? mongoAggregateRequest(source, database) : mongoRequest(source, database);
  const response = await api<{ documents: unknown[]; truncated: boolean; durationMs: number; limit: number }>(`/connections/${connectionId}/documents/${path}`, { method: "POST", signal, body });
  const documents = response.documents.length === 0 && emptyAs ? [emptyAs] : response.documents;
  return { columns: ["document"], columnTypes: ["BSON"], rows: documents.map(document => [document]), rowCount: documents.length, durationMs: response.durationMs, truncated: response.truncated, policyNotice: response.truncated ? `Document limit: ${response.limit}` : undefined };
}

// The plan of a find() or aggregate(), the way Compass's Explain Plan shows
// it. analyze runs the query (executionStats) to report actual counts.
export function explainMongo(connectionId: string, typed: string, database: string, analyze: boolean, signal?: AbortSignal) {
  const { source } = expandMongoShellAlias(typed);
  if (isMongoInsertQuery(source)) throw new Error("Explain works on find() and aggregate() queries.");
  const aggregate = isMongoAggregateQuery(source);
  if (!aggregate && (isMongoCollectionDDL(source) || isMongoUpdateQuery(source) || isMongoDeleteQuery(source))) throw new Error("Explain works on find() and aggregate() queries.");
  // analyze is added to the request text, not reserialized, so large
  // numbers in the filter keep every digit (as when running it).
  const request = aggregate ? mongoAggregateRequest(source, database) : mongoRequest(source, database);
  return api<PlanResult>(`/connections/${connectionId}/documents/explain`, { method: "POST", signal, body: `${request.slice(0, -1)},"analyze":${analyze}}` });
}

export async function runElasticsearch({ connectionId, source, backup, signal }: NoSqlRun): Promise<QueryResult> {
  const request = parseElasticsearchRequest(source);
  if (request) {
    const response = await api<{ result?: unknown; text?: string; truncated?: boolean; durationMs: number } & BackupFields>(`/connections/${connectionId}/elasticsearch/request`, { method: "POST", signal, body: JSON.stringify({ ...request, backup }) });
    const { columns, columnTypes, rows } = elasticsearchReplyRows(response.result, response.text);
    return { columns, columnTypes, rows, rowCount: rows.length, durationMs: response.durationMs, truncated: response.truncated, policyNotice: backupNotice(response) ?? (response.truncated ? "The search size was lowered to the row limit." : undefined) };
  }
  const response = await api<{ documents: unknown[]; truncated: boolean; aggregations?: unknown; searchAfter?: unknown; durationMs: number; limit: number }>(`/connections/${connectionId}/elasticsearch/search`, { method: "POST", signal, body: source });
  // Aggregations and the sort values for the next search_after page have
  // no column of their own, so they show as one leading pseudo-document.
  // A search that produced neither sends both as null, and a row of two
  // nulls reads as a document with nothing in it and makes the count one
  // more than the number of hits, so it is only added when there is
  // something in it.
  const meta = response.aggregations != null || response.searchAfter != null
    ? [{
        ...(response.aggregations != null ? { _aggregations: response.aggregations } : {}),
        ...(response.searchAfter != null ? { _searchAfter: response.searchAfter } : {}),
      }]
    : [];
  const documents = [...meta, ...response.documents];
  return { columns: ["document"], columnTypes: ["JSON"], rows: documents.map(document => [document]), rowCount: documents.length, durationMs: response.durationMs, truncated: response.truncated, policyNotice: response.truncated ? `Result size: ${response.limit}` : undefined };
}

export async function runRedis({ connectionId, source, database, backup, signal }: NoSqlRun, position?: RedisPosition): Promise<QueryResult> {
  const command = isRedisCommand(source) ? redisCommandArgs(source) : null;
  const listing = command ? redisKeyListing(command) : null;
  if (command && listing === null) {
    const args = command;
    const body = JSON.stringify({ database, args, backup });
    const response = await api<{ result: unknown; truncated: boolean; durationMs: number } & BackupFields>(`/connections/${connectionId}/redis/command`, { method: "POST", signal, body });
    const { columns, rows } = redisReplyRows(response.result, args);
    return { columns, rows, rowCount: rows.length, durationMs: response.durationMs, truncated: response.truncated, policyNotice: backupNotice(response) ?? (response.truncated ? "Long lists are cut to the row limit." : undefined) };
  }
  const input = listing !== null ? { pattern: listing, limit: 1000 } : JSON.parse(source) as { pattern?: string; type?: string; limit?: number };
  const body = JSON.stringify({ database, pattern: input.pattern, type: input.type, limit: input.limit, ...position });
  const response = await api<{ entries: { key: string; type: string; ttl: number; value: unknown }[] | null; cursor: number; next?: RedisPosition; truncated?: boolean; durationMs: number; limit: number }>(`/connections/${connectionId}/redis/scan`, { method: "POST", signal, body });
  const entries = response.entries ?? [];
  // truncated also covers a last SCAN batch with more keys than the page,
  // where the server's cursor is already back at 0.
  const truncated = response.truncated ?? response.cursor !== 0;
  return { columns: ["key", "type", "ttl", "value"], rows: entries.map(e => [e.key, e.type, e.ttl, e.value]), rowCount: entries.length, durationMs: response.durationMs, truncated, nextScan: response.next ? { connectionId, database, source, position: response.next } : undefined, policyNotice: truncated ? "Scan incomplete" : undefined };
}

export async function runCassandra({ connectionId, source, database, backup, signal }: NoSqlRun): Promise<QueryResult> {
  const response = await api<{ columns: string[]; rows: unknown[][]; durationMs: number; truncated: boolean } & BackupFields>(`/connections/${connectionId}/cassandra/query`, { method: "POST", signal, body: JSON.stringify({ keyspace: database, query: source, limit: 1000, backup }) });
  return { columns: response.columns ?? [], rows: response.rows ?? [], rowCount: (response.rows ?? []).length, durationMs: response.durationMs, truncated: response.truncated, policyNotice: backupNotice(response) };
}
