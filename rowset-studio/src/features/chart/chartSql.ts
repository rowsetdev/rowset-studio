// Charts the whole result, not only the rows a grid loaded: wraps the
// statement in a GROUP BY that the database runs. Only for a single
// read-only query on a SQL engine, and only for charts whose every measure is
// an aggregate; everything else charts the loaded rows.
import { splitStatements, sqlTokens } from "../editor/sqlText.ts";
import { seriesLabel, type Aggregation, type ChartConfig, type ColumnKind, type TimeBucket } from "./chartData.ts";

export type Dialect = "duckdb" | "postgres" | "sqlite" | "mysql" | "sqlserver" | "clickhouse";

export function chartDialect(engine: string | undefined): Dialect | null {
  switch ((engine ?? "").toLowerCase()) {
    case "duckdb": return "duckdb";
    case "postgres":
    case "cockroachdb": return "postgres";
    case "sqlite": return "sqlite";
    case "mysql":
    case "mariadb": return "mysql";
    case "mssql":
    case "sqlserver": return "sqlserver";
    case "clickhouse": return "clickhouse";
    default: return null;
  }
}

export function quoteIdentifier(dialect: Dialect, name: string): string {
  if (dialect === "mysql" || dialect === "clickhouse") return "`" + name.replace(/`/g, "``") + "`";
  if (dialect === "sqlserver") return "[" + name.replace(/]/g, "]]") + "]";
  return '"' + name.replace(/"/g, '""') + '"';
}

function bucketExpression(dialect: Dialect, column: string, bucket: Exclude<TimeBucket, "auto">): string {
  if (bucket === "none") return column;
  switch (dialect) {
    case "duckdb":
    case "postgres": return `date_trunc('${bucket}', ${column})`;
    case "clickhouse": return { minute: `toStartOfMinute(${column})`, hour: `toStartOfHour(${column})`, day: `toStartOfDay(${column})`, week: `toMonday(${column})`, month: `toStartOfMonth(${column})`, quarter: `toStartOfQuarter(${column})`, year: `toStartOfYear(${column})` }[bucket];
    case "sqlite": return {
      minute: `strftime('%Y-%m-%d %H:%M:00', ${column})`, hour: `strftime('%Y-%m-%d %H:00:00', ${column})`, day: `date(${column})`,
      week: `date(${column}, 'weekday 0', '-6 days')`, month: `strftime('%Y-%m-01', ${column})`,
      quarter: `printf('%s-%02d-01', strftime('%Y', ${column}), (CAST(strftime('%m', ${column}) AS INTEGER) - 1) / 3 * 3 + 1)`, year: `strftime('%Y-01-01', ${column})`,
    }[bucket];
    case "mysql": return {
      minute: `DATE_FORMAT(${column}, '%Y-%m-%d %H:%i:00')`, hour: `DATE_FORMAT(${column}, '%Y-%m-%d %H:00:00')`, day: `DATE(${column})`,
      week: `DATE_SUB(DATE(${column}), INTERVAL WEEKDAY(${column}) DAY)`, month: `DATE_FORMAT(${column}, '%Y-%m-01')`,
      quarter: `MAKEDATE(YEAR(${column}), 1) + INTERVAL (QUARTER(${column}) - 1) QUARTER`, year: `MAKEDATE(YEAR(${column}), 1)`,
    }[bucket];
    case "sqlserver": return {
      minute: `DATEADD(minute, DATEDIFF(minute, 0, ${column}), 0)`, hour: `DATEADD(hour, DATEDIFF(hour, 0, ${column}), 0)`, day: `CAST(${column} AS date)`,
      week: `DATEADD(day, -((DATEPART(weekday, ${column}) + @@DATEFIRST - 2) % 7), CAST(${column} AS date))`, month: `DATEFROMPARTS(YEAR(${column}), MONTH(${column}), 1)`,
      quarter: `DATEFROMPARTS(YEAR(${column}), (DATEPART(quarter, ${column}) - 1) * 3 + 1, 1)`, year: `DATEFROMPARTS(YEAR(${column}), 1, 1)`,
    }[bucket];
  }
}

function aggregateExpression(dialect: Dialect, agg: Aggregation, column: string | null): string | null {
  switch (agg) {
    case "count": return column ? `COUNT(${column})` : "COUNT(*)";
    case "countDistinct": return column ? `COUNT(DISTINCT ${column})` : null;
    case "sum": return column && `SUM(${column})`;
    case "avg": return column && (dialect === "sqlserver" ? `AVG(CAST(${column} AS float))` : `AVG(${column})`);
    case "min": return column && `MIN(${column})`;
    case "max": return column && `MAX(${column})`;
    case "median":
      if (!column) return null;
      if (dialect === "duckdb" || dialect === "clickhouse") return `median(${column})`;
      if (dialect === "postgres") return `percentile_cont(0.5) WITHIN GROUP (ORDER BY ${column})`;
      return null;
    case "none": return null;
  }
}

/** The statement without a trailing semicolon, or why it can't be wrapped. */
export function wrappableQuery(sql: string, engine: string | undefined): { query: string } | { reason: string } {
  const dialect = chartDialect(engine);
  if (!dialect) return { reason: "This engine has no SQL to aggregate in." };
  const statements = splitStatements(sql, engine);
  if (statements.length !== 1) return { reason: "Run a single SELECT to chart the full result." };
  let query = statements[0].sql;
  const tokens = sqlTokens(query, { hashComments: dialect === "mysql" });
  const words = tokens.filter(token => token.kind === "word");
  const opening = tokens.find(token => token.kind !== "space" && token.kind !== "comment");
  const first = opening?.text === "(" ? "(" : words[0]?.text.toUpperCase();
  const readable = ["SELECT", "WITH", "VALUES", "TABLE", "("].concat(dialect === "duckdb" ? ["FROM"] : []);
  if (!first || !readable.includes(first)) return { reason: "Only a SELECT can be charted in the database." };
  if (words.some(token => /^(INSERT|UPDATE|DELETE|MERGE|INTO|CREATE|DROP|ALTER|TRUNCATE|GRANT|REVOKE|EXEC|EXECUTE|CALL|COPY|ATTACH|DETACH|PRAGMA|SET)$/i.test(token.text))) return { reason: "Only a read-only SELECT can be charted in the database." };
  if (dialect === "sqlserver" && first === "WITH") return { reason: "SQL Server can't wrap a WITH query; chart the loaded rows, or move the CTE into a view." };
  if (dialect === "sqlserver" && /\bORDER\s+BY\b/i.test(tokens.filter(token => token.kind !== "quoted" && token.kind !== "comment").map(token => token.text).join(" ")) && !/\b(TOP|OFFSET)\b/i.test(query)) return { reason: "SQL Server can't wrap a query that ends with ORDER BY; remove the ORDER BY to chart the full result." };
  query = query.replace(/;\s*$/, "");
  return { query };
}

export interface AggregateQuery {
  sql: string;
  /** Column names in the aggregated result. */
  x: string | null;
  group: string | null;
  series: string[];
}

/**
 * The GROUP BY that computes the chart in the database. Returns why not when
 * the chart needs raw rows (scatter, histogram, box plot, stock, range, a
 * measure without an aggregate) or the engine lacks a function.
 */
export function aggregateQuery(sql: string, engine: string | undefined, config: ChartConfig, xKind: ColumnKind | null, bucket: Exclude<TimeBucket, "auto">): AggregateQuery | { reason: string } {
  const dialect = chartDialect(engine);
  if (!dialect) return { reason: "This engine has no SQL to aggregate in." };
  if (!["bar", "line", "area", "pie", "donut", "heatmap"].includes(config.type)) return { reason: "This chart type plots individual rows." };
  const wrapped = wrappableQuery(sql, engine);
  if ("reason" in wrapped) return wrapped;
  const measures = config.type === "heatmap" ? config.series.slice(0, 1) : config.type === "pie" || config.type === "donut" ? config.series.slice(0, 1) : config.series;
  if (!measures.length) return { reason: "Choose a column to measure." };
  if (measures.some(series => series.agg === "none")) return { reason: "Choose an aggregate (sum, average, count…) for every series to chart the full result." };
  const q = (name: string) => quoteIdentifier(dialect, name);
  // Source columns are qualified: the output keeps their names as aliases,
  // and ClickHouse would otherwise read "order_date" in GROUP BY as the alias.
  const source = (name: string) => `rowset_chart.${q(name)}`;
  const select: string[] = [];
  const groupBy: string[] = [];
  // The aggregated columns keep the names the user knows: the X and group
  // columns their own, each measure its label ("Sum of revenue").
  const used = new Set<string>();
  const alias = (name: string) => { let unique = name, n = 2; while (used.has(unique.toLowerCase())) unique = `${name} (${n++})`; used.add(unique.toLowerCase()); return unique; };
  let x: string | null = null, group: string | null = null;
  if (config.x) {
    const expression = xKind === "time" ? bucketExpression(dialect, source(config.x), bucket) : source(config.x);
    x = alias(config.x);
    select.push(`${expression} AS ${q(x)}`);
    groupBy.push(expression);
  }
  const second = config.type === "heatmap" ? config.roles.y : config.type === "pie" || config.type === "donut" ? null : config.groupBy;
  if (second) {
    group = alias(second);
    select.push(`${source(second)} AS ${q(group)}`);
    groupBy.push(source(second));
  }
  const series: string[] = [];
  for (const measure of measures) {
    const expression = aggregateExpression(dialect, measure.agg, measure.column ? source(measure.column) : null);
    if (!expression) return { reason: `${measure.agg === "median" ? "Median" : "This aggregate"} isn't available in this engine's SQL; chart the loaded rows instead.` };
    const name = alias(seriesLabel(measure));
    select.push(`${expression} AS ${q(name)}`);
    series.push(name);
  }
  const lines = [`SELECT ${select.join(", ")}`, `FROM (\n${wrapped.query}\n) AS rowset_chart`];
  if (groupBy.length) lines.push(`GROUP BY ${groupBy.join(", ")}`);
  if (x) lines.push(`ORDER BY ${q(x)}`);
  return { sql: lines.join("\n"), x, group, series };
}

/**
 * The chart settings that draw an aggregated result: the same chart, but
 * every measure now names its aggregated column. Sums, counts, minimums and
 * maximums still add up into "Other"; averages, medians and distinct counts
 * of groups do not, so they show only the top groups.
 */
export function aggregatedConfig(config: ChartConfig, query: AggregateQuery): ChartConfig {
  const measures = config.type === "heatmap" || config.type === "pie" || config.type === "donut" ? config.series.slice(0, 1) : config.series;
  return {
    ...config,
    x: query.x,
    groupBy: config.type === "heatmap" || config.type === "pie" || config.type === "donut" ? null : query.group,
    roles: config.type === "heatmap" ? { ...config.roles, y: query.group ?? undefined } : config.roles,
    bucket: "none",
    series: measures.map((measure, index) => ({
      ...measure,
      column: query.series[index],
      agg: measure.agg === "min" || measure.agg === "max" ? measure.agg : "sum",
      name: seriesLabel(measure),
      foldable: !["avg", "median", "countDistinct"].includes(measure.agg),
    })),
  };
}

/** MIN, MAX and the distinct count of a time column, to pick a bucket for the whole result. */
export function timeSpanQuery(sql: string, engine: string | undefined, column: string): string | null {
  const dialect = chartDialect(engine);
  const wrapped = wrappableQuery(sql, engine);
  if (!dialect || "reason" in wrapped) return null;
  const q = (name: string) => quoteIdentifier(dialect, name);
  const source = `rowset_chart.${q(column)}`;
  return `SELECT MIN(${source}) AS ${q("low")}, MAX(${source}) AS ${q("high")}, COUNT(DISTINCT ${source}) AS ${q("distinct_count")}\nFROM (\n${wrapped.query}\n) AS rowset_chart`;
}
