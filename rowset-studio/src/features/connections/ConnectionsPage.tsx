import { useNavigate } from "react-router";
import { type ComponentType, useEffect, useState } from "react";
import { Button, Field, Input, Modal, PageHeader, Panel, SecondaryButton, Select } from "../../components/ui";
import { EnvBadge } from "../../components/EnvBadge";
import { Icon, type IconName } from "../../components/Icon";
import EngineLogo, { engineLabel } from "../../components/EngineLogo";
import { useAuth } from "../../lib/auth";
import { useInstance } from "../../lib/instance";
import { useActiveExtensions } from "../../app/extensions";
import { Connection } from "./api";
import ConnectionForm from "./ConnectionForm";
import { connectionAddress } from "./connectionURL";
import { mongoQuery } from "../editor/mongoQuery";
import { redisQuery } from "../editor/RedisQueryBar";
import { elasticsearchQuery } from "../editor/ElasticsearchQueryBar";
import { useConnections, useCreateDataset, useDeleteConnection, useTestConnection } from "./useConnections";

function defaultOpenSql(engine: string): string {
  if (engine === "mongodb") return mongoQuery();
  if (engine === "redis" || engine === "valkey") return redisQuery();
  if (engine === "elasticsearch") return elasticsearchQuery();
  // An empty tab, the same as New Query opens. A starter comment reads like
  // placeholder text but is content: a click lands the cursor at the end of
  // it, and the statement typed there is commented out.
  return "";
}

export default function ConnectionsPage() {
  const active = useActiveExtensions();
  const address = active.find((item) => item.connectionAddress)?.connectionAddress;
  const actions = active.flatMap((item) => item.connectionActions ?? []);
  const subtitle = active.find((item) => item.connectionsSubtitle)?.connectionsSubtitle ?? "Your saved database connections.";
  const { data: connections, isLoading, isError } = useConnections();
  const isAdmin = useAuth((s) => s.user?.role === "admin");
  const instance = useInstance().data;
  const navigate = useNavigate();
  const [showForm, setShowForm] = useState(false);
  const [showDataset, setShowDataset] = useState(false);
  const [engine, setEngine] = useState("all");
  const [environment, setEnvironment] = useState("all");
  const [search, setSearch] = useState("");
  // Bumped to tell every visible row to (re)test; rows react to it in an effect.
  const [testAllToken, setTestAllToken] = useState(0);
  const rows = (connections ?? []).filter((c) => {
    if (engine !== "all" && c.engine !== engine) return false;
    if (environment !== "all" && c.environment !== environment) return false;
    const haystack = `${c.name} ${c.alias} ${c.host} ${c.database} ${c.connectionUsername}`.toLowerCase();
    return haystack.includes(search.toLowerCase());
  });

  return (
    <div className="space-y-4">
      <PageHeader
        icon="plug"
        title="Connections"
        subtitle={subtitle}
        actions={isAdmin ? (
          <div className="flex flex-wrap items-center gap-2">
            {rows.length > 0 && <SecondaryButton onClick={() => setTestAllToken((t) => t + 1)}><Icon name="check" size={13} /> Test all ({rows.length})</SecondaryButton>}
            {instance?.desktop && instance.duckdb && <SecondaryButton title="Query a CSV, JSON or Parquet file with SQL" onClick={() => setShowDataset(true)}><Icon name="upload" size={13} /> Analyze a file</SecondaryButton>}
            <Button onClick={() => setShowForm(true)}>New connection</Button>
          </div>
        ) : undefined}
      />

      <Panel className="grid gap-2 p-2.5 md:grid-cols-[180px_160px_minmax(0,1fr)]">
        <Select value={engine} onChange={(e) => setEngine(e.target.value)}>
          <option value="all">All engines</option>
          <option value="postgres">PostgreSQL</option>
          <option value="mssql">SQL Server</option>
          <option value="mysql">MySQL</option>
          <option value="mariadb">MariaDB</option>
          <option value="sqlite">SQLite</option><option value="duckdb">DuckDB</option><option value="clickhouse">ClickHouse</option><option value="mongodb">MongoDB</option><option value="cockroachdb">CockroachDB</option><option value="redis">Redis</option><option value="valkey">Valkey</option><option value="cassandra">Cassandra</option><option value="elasticsearch">Elasticsearch</option>
        </Select>
        <Select value={environment} onChange={(e) => setEnvironment(e.target.value)}>
          <option value="all">All environments</option>
          <option value="prod">Prod</option>
          <option value="test">Test</option>
          <option value="dev">Dev</option>
        </Select>
        <Input placeholder="Search connection, host, database..." value={search} onChange={(e) => setSearch(e.target.value)} />
      </Panel>

      <Panel className="overflow-x-auto">
        {isLoading && <p className="p-4 text-slate-500">Loading…</p>}
        {isError && <p className="p-4 text-rose-600 dark:text-rose-400">Failed to load connections.</p>}

        {connections && connections.length === 0 && (
          <p className="p-4 text-slate-500">No connections yet. Create one to get started.</p>
        )}
        {connections && connections.length > 0 && rows.length === 0 && (
          <p className="p-4 text-slate-500">No matching connections.</p>
        )}

        {rows.length > 0 && (
          <table className="w-full text-left text-[13px]">
            <thead className="border-b border-slate-200 bg-slate-50 text-xs text-slate-500 dark:border-slate-800 dark:bg-slate-900/50">
              <tr>
                <th className="px-3 py-2.5 font-medium">Name</th>
                <th className="px-3 py-2.5 font-medium">Engine</th>
                <th className="px-3 py-2.5 font-medium">{address?.title ?? "Database"}</th>
                <th className="px-3 py-2.5 font-medium">Environment</th>
                <th className="px-3 py-2.5 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
              {rows.map((c) => (
                <ConnectionRow key={c.id} conn={c} isAdmin={isAdmin} Address={address?.cell} actions={actions} testAllToken={testAllToken} />
              ))}
            </tbody>
          </table>
        )}
      </Panel>

      {showForm && <ConnectionForm onClose={() => setShowForm(false)} />}
      {showDataset && <DatasetDialog onClose={() => setShowDataset(false)} onOpen={(connection) => {
        setShowDataset(false);
        navigate("/editor", { state: { openSql: "SELECT * FROM data LIMIT 100;", connectionId: connection.id, database: connection.database, title: connection.name } });
      }} />}
    </div>
  );
}

const DATASET_FILES = /\.(csv|json|jsonl|ndjson|parquet)$/i;

function DatasetDialog({ onClose, onOpen }: { onClose: () => void; onOpen: (connection: Connection) => void }) {
  const [file, setFile] = useState<File>();
  const [name, setName] = useState("");
  const [over, setOver] = useState(false);
  const [refused, setRefused] = useState("");
  const create = useCreateDataset();
  const choose = (selected?: File) => {
    if (!selected || create.isPending) return;
    create.reset();
    if (!DATASET_FILES.test(selected.name)) { setRefused(`${selected.name} is not a CSV, JSON or Parquet file.`); return; }
    setRefused("");
    setFile(selected);
    setName(selected.name.replace(/\.[^.]+$/, ""));
  };
  return (
    <Modal title="Analyze a file" onClose={onClose} showCloseButton={!create.isPending} size="lg" footer={<>
      <SecondaryButton onClick={onClose} disabled={create.isPending}>Cancel</SecondaryButton>
      <Button type="submit" form="dataset-form" disabled={!file || !name.trim() || create.isPending}>{create.isPending ? "Opening…" : "Open in Query"}</Button>
    </>}>
      <form id="dataset-form" className="space-y-4" onSubmit={(event) => {
        event.preventDefault();
        if (file && name.trim() && !create.isPending) create.mutate({ file, name: name.trim() }, { onSuccess: onOpen });
      }}>
        <p className="text-[13px] leading-5 text-slate-600 dark:text-slate-400">
          Query a file with SQL, without a database server. Rowset copies it into a local DuckDB table named <code className="font-mono text-slate-900 dark:text-slate-100">data</code> and
          adds it to your connections. The file itself is not changed and nothing leaves this computer.
        </p>
        <label
          onDragOver={(event) => { event.preventDefault(); setOver(true); }}
          onDragLeave={() => setOver(false)}
          onDrop={(event) => { event.preventDefault(); setOver(false); choose(event.dataTransfer.files[0]); }}
          className={`flex min-h-32 cursor-pointer flex-col items-center justify-center gap-1.5 rounded-lg border border-dashed p-4 text-center transition focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/20 ${over ? "border-brand-500 bg-brand-500/5" : "border-slate-300 hover:border-slate-400 hover:bg-slate-50 dark:border-slate-700 dark:hover:border-slate-600 dark:hover:bg-slate-900"}`}
        >
          <Icon name={file ? "table" : "upload"} size={20} className="text-slate-400" />
          <span className="max-w-full break-all text-[13px] font-medium text-slate-800 dark:text-slate-100">{file ? file.name : "Drop a file here, or click to choose one"}</span>
          <span className="text-[12px] text-slate-500 dark:text-slate-400">{file ? `${fileSize(file.size)} · click to choose another` : "CSV, JSON, NDJSON or Parquet, up to 256 MB"}</span>
          <input type="file" aria-label="File to analyze" accept=".csv,.json,.jsonl,.ndjson,.parquet" className="sr-only" disabled={create.isPending} onChange={(event) => choose(event.target.files?.[0])} />
        </label>
        {file && <Field label="Connection name">
          <Input value={name} onChange={(event) => setName(event.target.value)} required maxLength={200} disabled={create.isPending} />
        </Field>}
        {(refused || create.error) && <p role="alert" className="text-[13px] text-rose-600 dark:text-rose-400">{refused || create.error?.message}</p>}
      </form>
    </Modal>
  );
}

function fileSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`;
  return bytes < 1024 * 1024 ? `${(bytes / 1024).toFixed(1)} KB` : `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

function ConnectionRow({
  conn,
  isAdmin,
  Address,
  actions,
  testAllToken,
}: {
  conn: Connection;
  isAdmin: boolean;
  Address?: ComponentType<{ connection: Connection; isAdmin: boolean }>;
  actions: ComponentType<{ connection: Connection }>[];
  testAllToken: number;
}) {
  const navigate = useNavigate();
  const test = useTestConnection();
  const del = useDeleteConnection();
  const [editing, setEditing] = useState(false);
  const [duplicating, setDuplicating] = useState(false);
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    if (testAllToken > 0) test.mutate(conn.id);
    // Runs once per bump of the shared token; test.mutate is stable across renders.
  }, [testAllToken]);

  return (
    <tr className="text-slate-700 hover:bg-slate-50 dark:text-slate-300 dark:hover:bg-slate-900/70">
      <td className="px-3 py-2.5">
        <div className="flex items-center gap-1.5">
          <span className="font-medium text-slate-900 dark:text-slate-100">{conn.name}</span>
          {conn.readOnly && (
            <span title="Read-only: writes are blocked" className="inline-flex shrink-0 items-center gap-0.5 whitespace-nowrap rounded bg-slate-100 px-1 py-0.5 text-[10px] font-medium text-slate-500 dark:bg-slate-800 dark:text-slate-400">
              <Icon name="lock" size={10} /> Read-only
            </span>
          )}
        </div>
        <div className="font-mono text-[11px] text-slate-400">{conn.alias || conn.name}</div>
      </td>
      <td className="px-3 py-2.5">
        <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-slate-600 dark:text-slate-400">
          <EngineLogo engine={conn.engine} size={16} />
          {engineLabel(conn.engine)}
        </span>
      </td>
      <td className="min-w-40 break-all px-3 py-2.5 font-mono text-[12px] text-slate-500 dark:text-slate-400">
        {Address ? <Address connection={conn} isAdmin={isAdmin} /> : <span>{connectionAddress(conn)}</span>}
      </td>
      <td className="px-3 py-2.5">
        <EnvBadge env={conn.environment} />
      </td>
      <td className="px-3 py-2.5">
        <div className="flex items-center justify-end gap-1.5">
          <TestStatus result={test.data} pending={test.isPending} />
          <SecondaryButton className="!h-7 !px-2.5 !text-xs" onClick={() => navigate("/editor", { state: { openSql: defaultOpenSql(conn.engine), connectionId: conn.id, database: conn.database, title: conn.name } })}>Open</SecondaryButton>
          {actions.map((Action, index) => <Action key={index} connection={conn} />)}
          {isAdmin && (
            <>
              <RowAction icon="check" label="Test" onClick={() => test.mutate(conn.id)} disabled={test.isPending} />
              <RowAction icon="pencil" label="Edit" onClick={() => setEditing(true)} />
              <RowAction icon="copy" label="Duplicate" onClick={() => setDuplicating(true)} />
              <RowAction icon="close" label="Delete" danger onClick={() => setDeleting(true)} disabled={del.isPending} />
            </>
          )}
        </div>
        {editing && <ConnectionForm connection={conn} onClose={() => setEditing(false)} />}
        {duplicating && <ConnectionForm connection={conn} duplicate onClose={() => setDuplicating(false)} />}
        {deleting && <Modal title="Delete connection" onClose={() => setDeleting(false)} footer={<>
          <SecondaryButton onClick={() => setDeleting(false)}>Cancel</SecondaryButton>
          <Button className="!bg-rose-600 hover:!bg-rose-700" disabled={del.isPending} onClick={() => del.mutate(conn.id, { onSuccess: () => setDeleting(false) })}>{del.isPending ? "Deleting…" : "Delete connection"}</Button>
        </>}>
          <p className="text-[13px] leading-5 text-slate-600 dark:text-slate-300">
            Remove <strong className="break-all text-slate-900 dark:text-slate-100">{conn.name}</strong> and its saved credentials from Rowset? The database itself is not touched.
          </p>
          {del.error && <p role="alert" className="mt-2 text-[13px] text-rose-600 dark:text-rose-400">{del.error.message}</p>}
        </Modal>}
      </td>
    </tr>
  );
}

// The label gives way to its icon where the table has no room for both.
function RowAction({ icon, label, danger, ...props }: { icon: IconName; label: string; danger?: boolean; disabled?: boolean; onClick: () => void }) {
  return (
    <SecondaryButton title={label} aria-label={label} className={`!h-7 !px-2 !text-xs xl:!px-2.5 ${danger ? "!border-rose-200 !text-rose-600 hover:!bg-rose-50 dark:!border-rose-500/30 dark:!text-rose-400 dark:hover:!bg-rose-500/10" : ""}`} {...props}>
      <Icon name={icon} size={13} /> <span className="hidden xl:inline">{label}</span>
    </SecondaryButton>
  );
}

function TestStatus({
  result,
  pending,
}: {
  result?: { ok: boolean; latencyMs: number; error?: string };
  pending: boolean;
}) {
  if (pending) return <span className="whitespace-nowrap text-xs text-slate-500">Testing…</span>;
  if (!result) return null;
  return result.ok ? (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-xs text-emerald-600 dark:text-emerald-400">
      <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" /> {result.latencyMs} ms
    </span>
  ) : (
    <span
      className="inline-flex items-center gap-1.5 text-xs text-rose-600 dark:text-rose-400"
      title={result.error}
    >
      <span className="h-1.5 w-1.5 rounded-full bg-rose-500" /> Unreachable
    </span>
  );
}
