// SQLite and DuckDB name a database by its file's full path; the file name is
// what tells one from another in a tree or a picker.
export function databaseLabel(engine: string | undefined, name: string): string {
  return engine === "sqlite" || engine === "duckdb" ? name.split(/[\\/]/).pop() || name : name;
}
