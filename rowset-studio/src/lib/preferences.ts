const ROW_BACKUP_KEY = "rowset.editor.backupRows";

// Saving rows before UPDATE/DELETE is on unless the user turned it off.
export function rowBackupEnabled() {
  return localStorage.getItem(ROW_BACKUP_KEY) !== "off";
}

export function setRowBackupEnabled(on: boolean) {
  localStorage.setItem(ROW_BACKUP_KEY, on ? "on" : "off");
}

const GRID_DENSITY_KEY = "rowset.editor.gridDensity";

// A result grid shows as many columns as it can fit unless the user asks for
// the roomier rows. Dense goes the other way, to what a desktop database
// client fits on the same screen.
export function gridDensity(): "dense" | "compact" | "comfortable" {
  const stored = localStorage.getItem(GRID_DENSITY_KEY);
  return stored === "comfortable" || stored === "dense" ? stored : "compact";
}

export function setGridDensity(density: "dense" | "compact" | "comfortable") {
  localStorage.setItem(GRID_DENSITY_KEY, density);
}
