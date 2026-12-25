// How result grids are shown. Rowset keeps it in its own store; the browser
// copy only draws the first grid right before that answer arrives.
import { create } from "zustand";
import { api } from "../lib/api.ts";
import type { GridDensity } from "../features/editor/gridLayout";

export interface GridSettings {
  density: GridDensity;
  digitGroups: boolean;
}

const CACHE_KEY = "rowset.editor.grid";
const isDensity = (value: unknown): value is GridDensity => value === "compact" || value === "default" || value === "roomy";

/** The settings this browser knows, or null when nothing was ever chosen in it. */
export function browserGridSettings(storage: Pick<Storage, "getItem">): GridSettings | null {
  try {
    const cached = JSON.parse(storage.getItem(CACHE_KEY) ?? "null");
    if (isDensity(cached?.density)) return { density: cached.density, digitGroups: cached.digitGroups === true };
  } catch { /* not ours: use what is below */ }
  // Up to 0.1.21 the browser held them under these keys and names.
  const density = storage.getItem("rowset.editor.gridDensity");
  const digits = storage.getItem("rowset.editor.gridDigitGroups");
  if (density === null && digits === null) return null;
  const names: Record<string, GridDensity> = { dense: "compact", compact: "default", comfortable: "roomy" };
  return { density: names[density ?? ""] ?? "default", digitGroups: digits === "on" };
}

interface GridSettingsState extends GridSettings {
  /** The last change is only in this browser: Rowset could not store it. */
  unsaved: boolean;
}

export const useGridSettings = create<GridSettingsState>(() => ({
  density: "default",
  digitGroups: false,
  ...(typeof localStorage === "undefined" ? null : browserGridSettings(localStorage)),
  unsaved: false,
}));

// Counts the changes made here, so an answer that is older than one is dropped.
let changes = 0;
// One save at a time: the last choice is also the last one written.
let saving: Promise<void> = Promise.resolve();

function show({ density, digitGroups }: GridSettings) {
  localStorage.setItem(CACHE_KEY, JSON.stringify({ density, digitGroups }));
  useGridSettings.setState({ density, digitGroups });
}

export function changeGridSettings(change: Partial<GridSettings>): Promise<void> {
  const { density, digitGroups } = useGridSettings.getState();
  const next = { density, digitGroups, ...change };
  const mine = ++changes;
  show(next);
  saving = saving.then(async () => {
    if (mine !== changes) return;
    const unsaved = await api("/grid-settings", { method: "PUT", body: JSON.stringify(next) }).then(() => false, () => true);
    if (mine === changes) useGridSettings.setState({ unsaved });
  });
  return saving;
}

/** Reads the stored settings; a choice only this browser knows is stored. */
export async function loadGridSettings() {
  const before = changes;
  const stored = await api<GridSettings & { saved: boolean }>("/grid-settings").catch(() => null);
  if (!stored || before !== changes) return;
  if (stored.saved && isDensity(stored.density)) show(stored);
  else {
    const local = browserGridSettings(localStorage);
    if (local) await changeGridSettings(local);
  }
}
