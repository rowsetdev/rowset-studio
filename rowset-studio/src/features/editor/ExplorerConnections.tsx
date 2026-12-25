import { useNavigate } from "react-router";
import EngineLogo, { engineLabel } from "../../components/EngineLogo";
import { EnvBadge, envKind } from "../../components/EnvBadge";
import { Icon } from "../../components/Icon";
import RowMenu from "../../components/RowMenu";
import type { ExplorerConnection } from "./ExplorerPanel";

/** Opens the connection form over the Explorer; without a connection it adds one. */
export interface ConnectionActions {
  add: () => void;
  edit: (id: string) => void;
  duplicate: (id: string) => void;
}

/** The menu items that change a connection; empty for someone who may not. */
export function connectionMenu(id: string, actions: ConnectionActions | null) {
  return actions ? [
    { label: "Edit connection", onSelect: () => actions.edit(id) },
    { label: "Duplicate connection", onSelect: () => actions.duplicate(id) },
  ] : [];
}

/** The connections at the top of the Explorer: pick one for this tab, or add, edit and duplicate. */
export default function ExplorerConnections({ connections, activeConnectionId, open, onToggle, onSelect, actions }: {
  connections: ExplorerConnection[];
  activeConnectionId: string | null;
  open: boolean;
  onToggle: () => void;
  onSelect: (id: string) => void;
  actions: ConnectionActions | null;
}) {
  const navigate = useNavigate();
  return (
    <section aria-label="Connections" className="shrink-0 border-y border-slate-200 px-1 py-0.5 text-[12.5px] dark:border-slate-800">
      <div className="flex h-7 items-center gap-1 pr-1.5">
        <button type="button" aria-expanded={open} onClick={onToggle} className="flex h-6 min-w-0 flex-1 items-center gap-2 rounded-md px-1 text-left font-medium text-slate-800 hover:bg-slate-50 dark:text-slate-100 dark:hover:bg-slate-900">
          <span className="grid w-4 shrink-0 place-items-center text-slate-400"><Icon name={open ? "chevron-down" : "chevron-right"} size={12} /></span>
          <span className="truncate">Connections</span>
          <span className="text-[10.5px] font-normal tabular-nums text-slate-500 dark:text-slate-400">{connections.length}</span>
        </button>
        <button type="button" onClick={() => navigate("/connections")} className="rounded px-1 text-[11px] text-slate-500 hover:text-slate-800 dark:hover:text-slate-100">Manage</button>
        {actions && (
          <button type="button" onClick={actions.add} title="Add a connection" aria-label="Add a connection" className="grid h-6 w-6 place-items-center rounded-md border border-slate-200 text-slate-500 hover:bg-slate-50 hover:text-slate-800 dark:border-slate-800 dark:hover:bg-slate-900 dark:hover:text-slate-100">
            <Icon name="plus" size={14} />
          </button>
        )}
      </div>
      {open && (
        <ul className="max-h-40 overflow-auto pb-1 pl-4 pr-1.5">
          {connections.map(conn => {
            const active = conn.id === activeConnectionId;
            return (
              <li key={conn.id} className={`group flex h-7 items-center gap-1.5 rounded-md px-1 ${active ? "bg-slate-100 dark:bg-slate-800/60" : "hover:bg-slate-50 dark:hover:bg-slate-900"}`}>
                <button type="button" aria-current={active || undefined} onClick={() => onSelect(conn.id)} title={`Use ${conn.name} (${engineLabel(conn.engine)}) in this tab`} className="flex min-w-0 flex-1 items-center gap-2 text-left">
                  <EngineLogo engine={conn.engine} size={14} />
                  <span className={`truncate text-slate-800 dark:text-slate-100 ${active ? "font-medium" : ""}`}>{conn.name}</span>
                  {conn.readOnly && <span role="img" aria-label="Read-only" title="Read-only" className="shrink-0 text-slate-400"><Icon name="lock" size={11} /></span>}
                </button>
                {envKind(conn.environment) !== "dev" && <EnvBadge env={conn.environment} />}
                <RowMenu
                  label={`${conn.name} connection actions`}
                  className="opacity-60 group-hover:opacity-100"
                  items={[{ label: "Use in this tab", onSelect: () => onSelect(conn.id) }, ...connectionMenu(conn.id, actions)]}
                />
              </li>
            );
          })}
          {connections.length === 0 && <li className="px-1 py-1 text-xs text-slate-500">{actions ? "No connections yet. Add one with +." : "No connections yet."}</li>}
        </ul>
      )}
    </section>
  );
}
