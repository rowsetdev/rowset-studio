package engine

import "strings"

// Capabilities is the single backend authority for controls whose support
// differs by engine. API handlers still validate independently; Studio uses
// this map so it never advertises an operation the engine will reject.
type Capabilities struct {
	Transactions   bool `json:"transactions"`
	Explain        bool `json:"explain"`
	ExplainAnalyze bool `json:"explainAnalyze"`
	DDL            bool `json:"ddl"`
	SchemaScripts  bool `json:"schemaScripts"`
	IndexScripts   bool `json:"indexScripts"`
	CSVImport      bool `json:"csvImport"`
	CSVExport      bool `json:"csvExport"`
	JSONExport     bool `json:"jsonExport"`
	SQLExport      bool `json:"sqlExport"`
	CQLExport      bool `json:"cqlExport"`
	ParquetExport  bool `json:"parquetExport"`
	SSH            bool `json:"ssh"`
	Shared         bool `json:"shared"`
	MultiNode      bool `json:"multiNode"`
	DocumentWrite  bool `json:"documentWrite"`
	KeyWrite       bool `json:"keyWrite"`
}

func EngineCapabilities(name string) Capabilities {
	switch name {
	case "postgres", "mysql", "mariadb":
		return Capabilities{Transactions: true, Explain: true, ExplainAnalyze: true, DDL: true, IndexScripts: true, SchemaScripts: true, CSVImport: true, CSVExport: true, JSONExport: true, SQLExport: true, SSH: true, Shared: true, MultiNode: true}
	case "mssql", "sqlserver":
		return Capabilities{Transactions: true, Explain: true, ExplainAnalyze: true, DDL: true, IndexScripts: true, SchemaScripts: true, CSVImport: true, CSVExport: true, JSONExport: true, SQLExport: true, SSH: true, Shared: true, MultiNode: true}
	case "cockroachdb":
		return Capabilities{Transactions: true, Explain: true, ExplainAnalyze: true, DDL: true, IndexScripts: true, SchemaScripts: true, CSVImport: true, CSVExport: true, JSONExport: true, SQLExport: true, SSH: true, Shared: true, MultiNode: true}
	case "sqlite":
		// SQLite reads a plan with EXPLAIN QUERY PLAN but has no way to
		// report an actual one, so only the estimate is offered.
		return Capabilities{Transactions: true, Explain: true, DDL: true, IndexScripts: true, SchemaScripts: true, CSVImport: true, CSVExport: true, JSONExport: true, SQLExport: true}
	case "duckdb":
		return Capabilities{Transactions: true, Explain: true, ExplainAnalyze: true, DDL: true, IndexScripts: true, SchemaScripts: true, CSVImport: true, CSVExport: true, JSONExport: true, SQLExport: true, ParquetExport: DuckDBAvailable}
	case "clickhouse":
		return Capabilities{Explain: true, DDL: true, CSVExport: true, JSONExport: true, SSH: true}
	case "cassandra":
		return Capabilities{DDL: true, CSVImport: true, CSVExport: true, JSONExport: true, CQLExport: true, SSH: true, Shared: true, MultiNode: true}
	case "mongodb":
		// Transactions require a replica set or mongos; a standalone
		// mongod rejects the first write inside one with a clear driver
		// error, surfaced as-is rather than hidden behind this flag.
		return Capabilities{Transactions: true, Explain: true, ExplainAnalyze: true, DocumentWrite: true, CSVExport: true, JSONExport: true, SSH: true}
	case "elasticsearch":
		return Capabilities{DocumentWrite: true, DDL: true, SSH: true}
	case "redis", "valkey":
		return Capabilities{KeyWrite: true, SSH: true}
	default:
		return Capabilities{}
	}
}

func AllEngineCapabilities() map[string]Capabilities {
	result := map[string]Capabilities{}
	for _, name := range []string{"postgres", "mysql", "mariadb", "mssql", "cockroachdb", "sqlite", "duckdb", "clickhouse", "mongodb", "redis", "valkey", "cassandra", "elasticsearch"} {
		result[name] = EngineCapabilities(name)
	}
	return result
}

// Scheduled SELECTs use the pooled SQL query path. File databases and
// ClickHouse use that path too; document and CQL engines have separate APIs.
func SupportsScheduledSQL(name string) bool {
	switch name {
	case "mongodb", "redis", "valkey", "cassandra", "elasticsearch":
		return false
	default:
		return true
	}
}

// PostgresFamily reports whether an engine speaks PostgreSQL's wire protocol,
// catalogs and statement surface closely enough to be treated as PostgreSQL:
// PostgreSQL itself and CockroachDB.
func PostgresFamily(engineName string) bool {
	switch strings.ToLower(engineName) {
	case "postgres", "postgresql", "cockroachdb":
		return true
	}
	return false
}
