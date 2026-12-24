import { quoteIdentifier } from "./rowEdits.ts";
import type { RoutineInfo } from "./api";

// Splits a parameter list on the commas between parameters, not those inside
// a type such as numeric(12,2) or enum('a','b').
export function splitArguments(list: string): string[] {
  const parts: string[] = [];
  let depth = 0, quoted = "", start = 0;
  for (let index = 0; index < list.length; index++) {
    const char = list[index];
    if (quoted) { if (char === quoted) quoted = ""; continue; }
    if (char === "'" || char === '"' || char === "`") quoted = char;
    else if (char === "(") depth++;
    else if (char === ")") depth--;
    else if (char === "," && depth === 0) { parts.push(list.slice(start, index)); start = index + 1; }
  }
  parts.push(list.slice(start));
  return parts.map((part) => part.trim()).filter(Boolean);
}

const note = (argument: string) => argument.replaceAll("*/", "* /");

// A statement that runs the routine, with NULL standing where each argument
// goes. It is opened in a tab to be filled in, never run by itself.
export function routineCall(engine: string, schema: string, routine: RoutineInfo): string {
  const quote = (name: string) => quoteIdentifier(engine, name);
  const sqlServer = engine === "mssql" || engine === "sqlserver";
  // ClickHouse functions belong to the server, not to a database.
  const target = (engine === "clickhouse" ? [routine.name] : [schema, routine.name]).filter(Boolean).map(quote).join(".");
  // A PostgreSQL function returns its OUT parameters; the call leaves them out.
  const list = splitArguments(routine.arguments ?? "").filter((argument) => routine.kind === "procedure" || !argument.startsWith("OUT "));
  if (routine.kind === "procedure" && sqlServer) {
    const lines = list.map((argument) => `  ${argument.split(/\s/)[0]} = NULL /* ${note(argument)} */`);
    return `EXEC ${target}${lines.length ? `\n${lines.join(",\n")}` : ""};`;
  }
  const values = list.map((argument, index) => {
    // MySQL returns an OUT parameter through a session variable.
    const out = (engine === "mysql" || engine === "mariadb") && /^(OUT|INOUT)\s/.test(argument);
    return `  ${out ? `@p${index + 1}` : "NULL"}${index < list.length - 1 ? "," : ""} /* ${note(argument)} */`;
  });
  const call = `${target}(${values.length ? `\n${values.join("\n")}\n` : ""})`;
  if (routine.kind === "procedure") return `CALL ${call};`;
  return routine.table ? `SELECT * FROM ${call};` : `SELECT ${call};`;
}
