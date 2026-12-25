const ROW_BACKUP_KEY = "rowset.editor.backupRows";

// Saving rows before UPDATE/DELETE is on unless the user turned it off.
export function rowBackupEnabled() {
  return localStorage.getItem(ROW_BACKUP_KEY) !== "off";
}

export function setRowBackupEnabled(on: boolean) {
  localStorage.setItem(ROW_BACKUP_KEY, on ? "on" : "off");
}

const GRID_DENSITY_KEY = "rowset.editor.gridDensity";

// A result grid fits as many rows and columns on screen as a desktop database
// client does, unless the user asks for the roomier rows.
export function gridDensity(): "dense" | "compact" | "comfortable" {
  const stored = localStorage.getItem(GRID_DENSITY_KEY);
  return stored === "comfortable" || stored === "compact" ? stored : "dense";
}

export function setGridDensity(density: "dense" | "compact" | "comfortable") {
  localStorage.setItem(GRID_DENSITY_KEY, density);
}

const GRID_DIGITS_KEY = "rowset.editor.gridDigitGroups";

// Whether the grid sets the digits of large numbers in groups of three.
export function gridDigitGroups(): boolean {
  return localStorage.getItem(GRID_DIGITS_KEY) === "on";
}

export function setGridDigitGroups(on: boolean) {
  localStorage.setItem(GRID_DIGITS_KEY, on ? "on" : "off");
}
