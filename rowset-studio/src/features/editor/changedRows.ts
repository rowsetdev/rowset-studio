// MySQL and MariaDB count the rows an UPDATE actually changed, not the rows
// it matched: an UPDATE whose rows already hold the new values reports none,
// which reads as though the WHERE clause found nothing. Every other database
// Rowset speaks counts matched rows, so the difference is worth a sentence
// where it happens, rather than a number that looks like a failure.
export function changedRowsNote(engine: string | undefined, sql: string, rowsAffected: number): string {
  if (rowsAffected !== 0) return "";
  if (engine !== "mysql" && engine !== "mariadb") return "";
  if (!/^\s*(?:\/\*[\s\S]*?\*\/\s*|--[^\n]*\n\s*|#[^\n]*\n\s*)*update\b/i.test(sql)) return "";
  return " MySQL counts the rows an UPDATE changed, not the rows it matched, so rows that already hold these values are not counted.";
}
