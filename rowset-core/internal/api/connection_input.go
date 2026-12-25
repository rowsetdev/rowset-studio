package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

type connectionInput struct {
	Name             string  `json:"name"`
	Alias            *string `json:"alias"`
	Engine           string  `json:"engine"`
	Host             string  `json:"host"`
	Port             int     `json:"port"`
	Database         *string `json:"database"`
	Environment      string  `json:"environment"`
	TLSRequired      *bool   `json:"tlsRequired"`
	TLSMode          *string `json:"tlsMode"`
	TLSServerName    *string `json:"tlsServerName"`
	TLSCAPEM         *string `json:"tlsCaPem"`
	TLSClientCertPEM *string `json:"tlsClientCertPem"`
	// TLSClientKey is write-only: nil keeps the stored key, "" removes it.
	TLSClientKey        *string      `json:"tlsClientKey"`
	ConnectionUsername  string       `json:"connectionUsername"`
	TechnicalUsername   string       `json:"techUsername"`
	Password            string       `json:"password"`
	QueryTimeoutSeconds *int64       `json:"queryTimeoutSeconds"`
	Nodes               *[]nodeInput `json:"nodes"`
	// SSH tunnel. sshHost "" turns it off. The credential fields are
	// write-only: nil keeps what is stored, "" clears it.
	SSHHost              *string `json:"sshHost"`
	SSHPort              *int    `json:"sshPort"`
	SSHUser              *string `json:"sshUser"`
	SSHAuthMethod        *string `json:"sshAuthMethod"`
	SSHKnownHost         *string `json:"sshKnownHost"`
	SSHPassword          *string `json:"sshPassword"`
	SSHPrivateKey        *string `json:"sshPrivateKey"`
	SSHPassphrase        *string `json:"sshPassphrase"`
	ReadOnly             *bool   `json:"readOnly"`
	CassandraConsistency *string `json:"cassandraConsistency"`
	CassandraPageSize    *int    `json:"cassandraPageSize"`
}

type nodeInput struct {
	ID   *string `json:"id"`
	Name string  `json:"name"`
	Host string  `json:"host"`
	Port int     `json:"port"`
}

func normalizeConnectionInput(input connectionInput, existing *domain.Connection, orgID string) (domain.Connection, []domain.ConnectionNode, string) {
	if strings.TrimSpace(input.ConnectionUsername) == "" {
		input.ConnectionUsername = input.TechnicalUsername
	}
	input.Name, input.Engine, input.Host, input.ConnectionUsername = strings.TrimSpace(input.Name), strings.ToLower(strings.TrimSpace(input.Engine)), strings.TrimSpace(input.Host), strings.TrimSpace(input.ConnectionUsername)
	if input.Engine == "duckdb" && !engine.DuckDBAvailable {
		return domain.Connection{}, nil, "this build does not include DuckDB"
	}
	if engine.FileEngine(input.Engine) {
		if input.Database == nil {
			return domain.Connection{}, nil, "database file path is required"
		}
		if err := engine.ValidateDatabaseFile(*input.Database); err != nil {
			return domain.Connection{}, nil, err.Error()
		}
		input.Host, input.Port, input.ConnectionUsername = "localhost", 1, "local"
		off := engine.TLSDisable
		input.TLSMode = &off
		input.Nodes = nil
		if input.SSHHost != nil && *input.SSHHost != "" {
			return domain.Connection{}, nil, "local database files do not use SSH"
		}
	}
	if message := normalizeMongoSRV(&input); message != "" {
		return domain.Connection{}, nil, message
	}
	if input.Engine == "clickhouse" && input.ConnectionUsername == "" {
		input.ConnectionUsername = "default"
	}
	if input.Engine == "mongodb" && input.ConnectionUsername == "" && input.Password != "" {
		return domain.Connection{}, nil, "a MongoDB password requires a username"
	}
	if engine.AdditionalEngine(input.Engine) && input.Engine != "cassandra" && input.Nodes != nil && len(*input.Nodes) > 1 {
		return domain.Connection{}, nil, "additional engines currently support a single configured endpoint"
	}
	// One message per field. "Connection fields are required" left the
	// person comparing the form against the API to find which one was
	// missing, and a database reached without a password - a server started
	// for development, a cluster whose authentication is off - could not be
	// saved at all, though the same server connects from its own client.
	// Whether credentials are needed is the server's answer, given when the
	// connection is tested, not something to decide here.
	switch {
	case input.Name == "":
		return domain.Connection{}, nil, "a name is required"
	case input.Engine == "":
		return domain.Connection{}, nil, "an engine is required"
	case input.Host == "":
		return domain.Connection{}, nil, "a host is required"
	case input.Port < 1 || input.Port > 65535:
		return domain.Connection{}, nil, "a port between 1 and 65535 is required"
	}
	if input.Engine == "sqlserver" {
		input.Engine = "mssql"
	}
	defaults := map[string]string{"postgres": "postgres", "mysql": "mysql", "mariadb": "mysql", "mssql": "master", "sqlite": "", "duckdb": "", "clickhouse": "default", "mongodb": "admin", "cockroachdb": "defaultdb", "redis": "0", "valkey": "0", "cassandra": "system", "elasticsearch": ""}
	defaultDB, ok := defaults[input.Engine]
	if !ok {
		return domain.Connection{}, nil, "unsupported database engine"
	}
	database := defaultDB
	if input.Database != nil && strings.TrimSpace(*input.Database) != "" {
		database = strings.TrimSpace(*input.Database)
	}
	// Three environments, each with its own colour in Studio: dev, the one
	// between it and production (staging, pre-production, UAT, QA - stored
	// as "test"), and production. Common spellings of each are accepted so a
	// connection imported from elsewhere keeps its meaning.
	environment := strings.ToLower(strings.TrimSpace(input.Environment))
	switch environment {
	case "", "dev", "development", "local":
		environment = "dev"
	case "test", "testing", "stage", "staging", "preprod", "pre-prod", "preproduction", "pre-production", "uat", "qa":
		environment = "test"
	case "prod", "production", "prd", "live":
		environment = "prod"
	default:
		return domain.Connection{}, nil, "environment must be dev, test or prod"
	}
	alias := input.Alias
	tlsMode, serverName, caPEM, clientCert, clientKeySecret := engine.TLSVerifyFull, "", "", "", ""
	timeout := int64(600)
	readOnly := false
	cassandraConsistency, cassandraPageSize := "QUORUM", 1000
	connectionID, createdAt := id.New(), store.NowString()
	if existing != nil {
		connectionID, createdAt, timeout, readOnly = existing.ID, existing.CreatedAt, existing.QueryTimeoutSeconds, existing.ReadOnly
		tlsMode, serverName, caPEM, clientCert, clientKeySecret = existing.EffectiveTLSMode(), existing.TLSServerName, existing.TLSCAPEM, existing.TLSClientCertPEM, existing.TLSClientKeySecret
		if existing.CassandraConsistency != "" {
			cassandraConsistency = existing.CassandraConsistency
		}
		if existing.CassandraPageSize > 0 {
			cassandraPageSize = existing.CassandraPageSize
		}
	}
	if input.TLSMode != nil {
		mode, err := engine.NormalizeTLSMode(*input.TLSMode)
		if err != nil {
			return domain.Connection{}, nil, "tlsMode must be disable, require, verify-ca or verify-full"
		}
		tlsMode = mode
	} else if input.TLSRequired != nil {
		// Clients predating tlsMode: "on" never weakens a stored mode.
		if !*input.TLSRequired {
			tlsMode = engine.TLSDisable
		} else if tlsMode == engine.TLSDisable {
			tlsMode = engine.TLSVerifyFull
		}
	}
	if input.TLSServerName != nil {
		serverName = strings.TrimSpace(*input.TLSServerName)
	}
	if input.TLSCAPEM != nil {
		caPEM = strings.TrimSpace(*input.TLSCAPEM)
	}
	if input.TLSClientCertPEM != nil {
		clientCert = strings.TrimSpace(*input.TLSClientCertPEM)
	}
	if caPEM != "" {
		if err := engine.ValidateTLSSettings(engine.TLSSettings{Mode: engine.TLSVerifyFull, CAPEM: caPEM}); err != nil {
			return domain.Connection{}, nil, err.Error()
		}
	}
	if input.QueryTimeoutSeconds != nil {
		timeout = *input.QueryTimeoutSeconds
	}
	if timeout < 1 || timeout > 86400 {
		return domain.Connection{}, nil, "queryTimeoutSeconds must be between 1 and 86400"
	}
	if input.ReadOnly != nil {
		readOnly = *input.ReadOnly
	}
	if input.CassandraConsistency != nil {
		cassandraConsistency = strings.ToUpper(strings.TrimSpace(*input.CassandraConsistency))
	}
	allowedConsistency := map[string]bool{"ANY": true, "ONE": true, "TWO": true, "THREE": true, "QUORUM": true, "ALL": true, "LOCAL_QUORUM": true, "EACH_QUORUM": true, "LOCAL_ONE": true}
	if !allowedConsistency[cassandraConsistency] {
		return domain.Connection{}, nil, "unsupported Cassandra consistency"
	}
	if input.CassandraPageSize != nil {
		cassandraPageSize = *input.CassandraPageSize
	}
	if cassandraPageSize < 1 || cassandraPageSize > 10000 {
		return domain.Connection{}, nil, "cassandraPageSize must be between 1 and 10000"
	}
	connection := domain.Connection{ID: connectionID, OrgID: orgID, Name: input.Name, Alias: alias, Engine: input.Engine, Host: input.Host, Port: input.Port, Database: database, Environment: environment, TLSRequired: tlsMode != engine.TLSDisable, TLSMode: tlsMode, TLSServerName: serverName, TLSCAPEM: caPEM, TLSClientCertPEM: clientCert, TLSClientKeySecret: clientKeySecret, ConnectionUsername: input.ConnectionUsername, CreatedAt: createdAt, QueryTimeoutSeconds: timeout, ReadOnly: readOnly, CassandraConsistency: cassandraConsistency, CassandraPageSize: cassandraPageSize}
	if existing != nil {
		connection.SSHHost, connection.SSHPort, connection.SSHUser = existing.SSHHost, existing.SSHPort, existing.SSHUser
		connection.SSHAuthMethod, connection.SSHKnownHost = existing.SSHAuthMethod, existing.SSHKnownHost
		connection.SSHSecretID, connection.SSHPassphraseSecretID = existing.SSHSecretID, existing.SSHPassphraseSecretID
	}
	if message := applySSHFields(input, &connection); message != "" {
		return domain.Connection{}, nil, message
	}
	var nodeInputs []nodeInput
	if input.Nodes != nil {
		nodeInputs = *input.Nodes
	}
	nodes, message := buildNodes(connectionID, input.Host, input.Port, nodeInputs)
	return connection, nodes, message
}

func applySSHFields(input connectionInput, connection *domain.Connection) string {
	if input.SSHHost != nil {
		connection.SSHHost = strings.TrimSpace(*input.SSHHost)
	}
	if connection.SSHHost == "" {
		connection.SSHHost, connection.SSHPort, connection.SSHUser = "", 0, ""
		connection.SSHAuthMethod, connection.SSHKnownHost = "", ""
		connection.SSHSecretID, connection.SSHPassphraseSecretID = "", ""
		return ""
	}
	if input.SSHPort != nil {
		connection.SSHPort = *input.SSHPort
	}
	if connection.SSHPort == 0 {
		connection.SSHPort = 22
	}
	if input.SSHUser != nil {
		connection.SSHUser = strings.TrimSpace(*input.SSHUser)
	}
	if input.SSHAuthMethod != nil {
		connection.SSHAuthMethod = strings.ToLower(strings.TrimSpace(*input.SSHAuthMethod))
	}
	if connection.SSHAuthMethod == "" {
		connection.SSHAuthMethod = "password"
	}
	if input.SSHKnownHost != nil {
		connection.SSHKnownHost = strings.TrimSpace(*input.SSHKnownHost)
	}
	if connection.SSHUser == "" {
		return "an SSH tunnel needs a user"
	}
	if connection.SSHPort < 1 || connection.SSHPort > 65535 {
		return "the SSH port must be between 1 and 65535"
	}
	if connection.SSHAuthMethod != "password" && connection.SSHAuthMethod != "key" {
		return "the SSH authentication method must be password or key"
	}
	return ""
}

// normalizeMongoSRV accepts mongodb+srv://cluster.example.net as the host of
// a MongoDB connection: DNS names the servers and their ports, so the port
// is only a placeholder.
func normalizeMongoSRV(input *connectionInput) string {
	fix := func(host *string, port *int) string {
		name, srv := engine.MongoSRVHost(*host)
		if !srv {
			return ""
		}
		if input.Engine != "mongodb" {
			return "a mongodb+srv:// address belongs to a MongoDB connection"
		}
		if err := engine.ValidateMongoSRVHost(name); err != nil {
			return err.Error()
		}
		*host, *port = engine.MongoSRVScheme+name, 27017
		return ""
	}
	if message := fix(&input.Host, &input.Port); message != "" {
		return message
	}
	if input.Nodes != nil {
		nodes := slices.Clone(*input.Nodes)
		for index := range nodes {
			if message := fix(&nodes[index].Host, &nodes[index].Port); message != "" {
				return message
			}
		}
		input.Nodes = &nodes
	}
	return ""
}

func buildNodes(connectionID, fallbackHost string, fallbackPort int, input []nodeInput) ([]domain.ConnectionNode, string) {
	if len(input) == 0 {
		input = []nodeInput{{Name: "node-1", Host: fallbackHost, Port: fallbackPort}}
	}
	names, endpoints := map[string]bool{}, map[string]bool{}
	now := store.NowString()
	result := make([]domain.ConnectionNode, 0, len(input))
	for _, item := range input {
		item.Name, item.Host = strings.TrimSpace(item.Name), strings.TrimSpace(item.Host)
		nameKey, endpoint := strings.ToLower(item.Name), strings.ToLower(item.Host)+":"+strconv.Itoa(item.Port)
		if item.Name == "" || item.Host == "" || item.Port < 1 || item.Port > 65535 {
			return nil, "each node requires a name, host and valid port"
		}
		if names[nameKey] || endpoints[endpoint] {
			return nil, "node names and endpoints must be unique"
		}
		names[nameKey], endpoints[endpoint] = true, true
		nodeID := id.New()
		if item.ID != nil && strings.TrimSpace(*item.ID) != "" {
			nodeID = strings.TrimSpace(*item.ID)
		}
		result = append(result, domain.ConnectionNode{ID: nodeID, ConnectionID: connectionID, Name: item.Name, Host: item.Host, Port: item.Port, DetectedRole: "unknown", Health: "unknown", ReadOnly: true, CreatedAt: now})
	}
	return result, ""
}

// decodeConnectionInput decodes a connection request body, leaving the fields
// that save hooks claim to those hooks, and returns the raw body.
func (s *Server) decodeConnectionInput(w http.ResponseWriter, r *http.Request, input *connectionInput) ([]byte, bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid JSON request")
		return nil, false
	}
	strict := body
	if len(s.connectionFields) > 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(body, &fields) == nil {
			for name := range s.connectionFields {
				delete(fields, name)
			}
			strict, _ = json.Marshal(fields)
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(strict))
	return body, decodeJSON(w, r, input)
}
