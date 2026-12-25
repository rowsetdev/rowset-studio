package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
	"golang.org/x/crypto/ssh"
)

func (s *Server) listConnections(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	connections, err := s.store.ListConnections(r.Context(), identity.OrgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "failed to list connections")
		return
	}
	// One read for every connection's nodes, and one grant lookup per
	// connection: asking per connection, and then again while building each
	// response, made a list of twenty connections dozens of round trips.
	nodes := map[string][]domain.ConnectionNode{}
	if all, err := s.store.ListAllConnectionNodes(r.Context()); err == nil {
		for _, node := range all {
			nodes[node.ConnectionID] = append(nodes[node.ConnectionID], node)
		}
	}
	grants := map[string]ConnectionGrant{}
	visible := connections[:0]
	for _, connection := range connections {
		grant, ok := s.connectionGrant(r.Context(), identity, connection.ID)
		if !ok && !identity.IsAdmin() {
			continue
		}
		grants[connection.ID] = grant
		visible = append(visible, connection)
	}
	connections = visible
	output := make([]map[string]any, 0, len(connections))
	for _, connection := range connections {
		grant := grants[connection.ID]
		output = append(output, s.connectionJSONWith(r, connection, identity, nodes[connection.ID], &grant))
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": output})
}

func (s *Server) connectionJSON(r *http.Request, connection domain.Connection, identity domain.Identity) map[string]any {
	nodes, _ := s.store.ListConnectionNodes(r.Context(), connection.ID)
	return s.connectionJSONWith(r, connection, identity, nodes, nil)
}

// connectionJSONWith renders one connection from nodes and a grant the caller
// already has, so a listing reads neither of them per connection. grant nil
// means look it up here.
func (s *Server) connectionJSONWith(r *http.Request, connection domain.Connection, identity domain.Identity, nodes []domain.ConnectionNode, grant *ConnectionGrant) map[string]any {
	if nodes == nil {
		nodes = []domain.ConnectionNode{}
	}
	alias := connection.Name
	if connection.Alias != nil {
		alias = *connection.Alias
	}
	result := map[string]any{"id": connection.ID, "name": connection.Name, "alias": alias, "engine": connection.Engine, "host": connection.Host, "port": connection.Port, "database": connection.Database, "environment": connection.Environment, "tlsRequired": connection.EffectiveTLSMode() != engine.TLSDisable, "tlsMode": connection.EffectiveTLSMode(), "tlsServerName": connection.TLSServerName, "tlsCaPem": connection.TLSCAPEM, "tlsClientCertPem": connection.TLSClientCertPEM, "tlsClientKeyConfigured": connection.TLSClientKeySecret != "", "connectionUsername": connection.ConnectionUsername, "techUsername": connection.ConnectionUsername, "createdAt": connection.CreatedAt, "queryTimeoutSeconds": connection.QueryTimeoutSeconds, "readOnly": connection.ReadOnly, "cassandraConsistency": connection.CassandraConsistency, "cassandraPageSize": connection.CassandraPageSize, "sshHost": connection.SSHHost, "sshPort": connection.SSHPort, "sshUser": connection.SSHUser, "sshAuthMethod": connection.SSHAuthMethod, "sshKnownHost": connection.SSHKnownHost, "sshConfigured": connection.SSHSecretID != "", "nodes": nodes}
	for _, detail := range s.connectionDetails {
		detail(r.Context(), connection, result)
	}
	if identity.IsAdmin() && len(nodes) > 1 {
		// An administrator is allowed to choose either verified role. Expose
		// that capability just like a user-selectable role policy so personal
		// desktop owners get the Primary/Secondary control in the editor.
		result["nodePolicy"] = "user_selectable"
		result["defaultNodeRole"] = "primary"
	} else if !identity.IsAdmin() {
		if grant == nil {
			if found, ok := s.connectionGrant(r.Context(), identity, connection.ID); ok {
				grant = &found
			}
		}
		if grant != nil {
			result["nodePolicy"] = grant.NodePolicy
			result["defaultNodeRole"] = grant.DefaultNodeRole
		}
	}
	return result
}
func (s *Server) createConnection(w http.ResponseWriter, r *http.Request) {
	var input connectionInput
	body, ok := s.decodeConnectionInput(w, r, &input)
	if !ok {
		return
	}
	s.saveNewConnection(w, r, input, body, nil)
}

// duplicateConnection saves the form as a new connection that starts from a
// stored one. A secret left blank is copied here, so it never reaches the
// browser, and the rules set for the original apply to the copy too.
func (s *Server) duplicateConnection(w http.ResponseWriter, r *http.Request) {
	source, err := s.store.Connection(r.Context(), r.PathValue("id"))
	if err != nil || source.OrgID != identityFromContext(r.Context()).OrgID {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "connection not found")
		return
	}
	var input connectionInput
	body, ok := s.decodeConnectionInput(w, r, &input)
	if !ok {
		return
	}
	stored, err := s.engineConnection(r, source, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the stored credentials are unreadable")
		return
	}
	fillStoredSecrets(&input, stored)
	s.saveNewConnection(w, r, input, body, &source)
}

// copyConnectionRules gives a copy the policies scoped to its original: a
// rule that blocks a table there should not quietly be missing here.
func (s *Server) copyConnectionRules(ctx context.Context, source, target domain.Connection) error {
	overrides, err := s.store.ListPolicyOverrides(ctx, source.OrgID)
	if err != nil {
		return err
	}
	for _, item := range overrides {
		if key, scope, scoped := strings.Cut(item.Key, "@"); scoped && scope == source.ID {
			if err := s.store.SetPolicyOverride(ctx, id.New(), source.OrgID, scopedPolicyKey(key, &target.ID, nil), item.Enabled, item.Config); err != nil {
				return err
			}
		}
	}
	rules, err := s.store.ListCustomPolicies(ctx, source.OrgID)
	if err != nil {
		return err
	}
	for _, rule := range rules {
		if rule.ConnectionID == nil || *rule.ConnectionID != source.ID {
			continue
		}
		rule.ID, rule.ConnectionID, rule.CreatedAt = id.New(), &target.ID, store.NowString()
		if err := s.store.CreateCustomPolicy(ctx, rule); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) saveNewConnection(w http.ResponseWriter, r *http.Request, input connectionInput, body []byte, source *domain.Connection) bool {
	connection, nodes, message := normalizeConnectionInput(input, nil, identityFromContext(r.Context()).OrgID)
	if message != "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", message)
		return false
	}
	if taken, err := s.connectionNameTaken(r.Context(), connection.OrgID, connection.Name, ""); err != nil {
		writeStoreError(w, err)
		return false
	} else if taken {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "a connection named \""+connection.Name+"\" already exists")
		return false
	}
	if s.vault == nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "secret vault unavailable")
		return false
	}
	createdKey, _, ok := s.applyTLSClientKey(w, r, input, &connection, nil)
	if !ok {
		return false
	}
	createdSSH, _, ok := s.applySSHSecrets(w, r, input, &connection, nil)
	if !ok {
		if createdKey != "" {
			_ = s.store.DeleteSecret(r.Context(), createdKey)
		}
		return false
	}
	discardKey := func() {
		if createdKey != "" {
			_ = s.store.DeleteSecret(r.Context(), createdKey)
		}
		s.rollbackSecrets(r, createdSSH)
	}
	passwordID, ok := s.storeSecret(w, r, input.Password)
	if !ok {
		discardKey()
		return false
	}
	connection.SecretID = passwordID
	if err := s.store.CreateConnection(r.Context(), connection); err != nil {
		_ = s.store.DeleteSecret(r.Context(), passwordID)
		discardKey()
		writeStoreError(w, err)
		return false
	}
	if err := s.store.ReplaceConnectionNodes(r.Context(), connection.ID, nodes); err != nil {
		_ = s.store.DeleteConnection(r.Context(), connection.ID)
		_ = s.store.DeleteSecret(r.Context(), passwordID)
		discardKey()
		writeStoreError(w, err)
		return false
	}
	var err error
	if source != nil {
		err = s.copyConnectionRules(r.Context(), *source, connection)
	}
	if err == nil {
		err = s.runConnectionSaveHooks(r.Context(), connection, true, body)
	}
	if err != nil {
		_ = s.store.DeleteConnection(r.Context(), connection.ID)
		_ = s.store.DeleteSecret(r.Context(), passwordID)
		discardKey()
		writeStoreError(w, err)
		return false
	}
	writeJSON(w, http.StatusCreated, s.connectionJSON(r, connection, identityFromContext(r.Context())))
	return true
}

func (s *Server) updateConnection(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	existing, err := s.store.Connection(r.Context(), r.PathValue("id"))
	if err != nil || existing.OrgID != identity.OrgID {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "connection not found")
		return
	}
	var input connectionInput
	body, ok := s.decodeConnectionInput(w, r, &input)
	if !ok {
		return
	}
	connection, nodes, message := normalizeConnectionInput(input, &existing, identity.OrgID)
	if message != "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", message)
		return
	}
	if taken, err := s.connectionNameTaken(r.Context(), connection.OrgID, connection.Name, connection.ID); err != nil {
		writeStoreError(w, err)
		return
	} else if taken {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "a connection named \""+connection.Name+"\" already exists")
		return
	}
	connection.SecretID = existing.SecretID
	createdKey, replacedKey, ok := s.applyTLSClientKey(w, r, input, &connection, &existing)
	if !ok {
		return
	}
	createdSSH, replacedSSH, ok := s.applySSHSecrets(w, r, input, &connection, &existing)
	if !ok {
		if createdKey != "" {
			_ = s.store.DeleteSecret(r.Context(), createdKey)
		}
		return
	}
	discardKey := func() {
		if createdKey != "" {
			_ = s.store.DeleteSecret(r.Context(), createdKey)
		}
		s.rollbackSecrets(r, createdSSH)
	}
	newSecretID := ""
	if input.Password != "" {
		if newSecretID, ok = s.storeSecret(w, r, input.Password); !ok {
			discardKey()
			return
		}
		connection.SecretID = newSecretID
	}
	if err := s.store.UpdateConnection(r.Context(), connection); err != nil {
		if newSecretID != "" {
			_ = s.store.DeleteSecret(r.Context(), newSecretID)
		}
		discardKey()
		writeStoreError(w, err)
		return
	}
	if input.Nodes == nil {
		nodes, _ = s.store.ListConnectionNodes(r.Context(), connection.ID)
		if len(nodes) == 1 {
			nodes[0].Host, nodes[0].Port, nodes[0].DetectedRole, nodes[0].Health, nodes[0].ReadOnly, nodes[0].LastCheckedAt, nodes[0].LastError = connection.Host, connection.Port, "unknown", "unknown", true, nil, nil
		}
	}
	if len(nodes) == 0 {
		nodes, _ = buildNodes(connection.ID, connection.Host, connection.Port, nil)
	}
	if err := s.store.ReplaceConnectionNodes(r.Context(), connection.ID, nodes); err != nil {
		_ = s.store.UpdateConnection(r.Context(), existing)
		if newSecretID != "" {
			_ = s.store.DeleteSecret(r.Context(), newSecretID)
		}
		discardKey()
		writeStoreError(w, err)
		return
	}
	if newSecretID != "" {
		_ = s.store.DeleteSecret(r.Context(), existing.SecretID)
	}
	if replacedKey != "" {
		_ = s.store.DeleteSecret(r.Context(), replacedKey)
	}
	s.rollbackSecrets(r, replacedSSH)
	_ = s.engines.Invalidate(connection.ID)
	_ = s.store.DeleteSchemaSnapshots(r.Context(), connection.ID)
	if err := s.runConnectionSaveHooks(r.Context(), connection, false, body); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.connectionJSON(r, connection, identity))
}

func (s *Server) deleteConnection(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	connection, err := s.store.Connection(r.Context(), r.PathValue("id"))
	if err != nil || connection.OrgID != identity.OrgID {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "connection not found")
		return
	}
	if err := s.store.DeleteConnection(r.Context(), connection.ID); err != nil {
		writeStoreError(w, err)
		return
	}
	_ = s.store.DeleteSecret(r.Context(), connection.SecretID)
	if connection.TLSClientKeySecret != "" {
		_ = s.store.DeleteSecret(r.Context(), connection.TLSClientKeySecret)
	}
	for _, secretID := range []string{connection.SSHSecretID, connection.SSHPassphraseSecretID} {
		if secretID != "" {
			_ = s.store.DeleteSecret(r.Context(), secretID)
		}
	}
	_ = s.engines.Invalidate(connection.ID)
	_ = s.store.DeleteSchemaSnapshots(r.Context(), connection.ID)
	s.closeConnectionTransactions(connection.ID)
	s.topologyMu.Lock()
	delete(s.topologyLocks, connection.ID)
	s.topologyMu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) engineConnection(r *http.Request, connection domain.Connection, database string) (engine.Connection, error) {
	return s.engineConnectionAt(r.Context(), connection, database, connection.Host, connection.Port)
}

func (s *Server) engineConnectionAt(ctx context.Context, connection domain.Connection, database, host string, port int) (engine.Connection, error) {
	if engine.FileEngine(connection.Engine) && database != "" && database != connection.Database {
		return engine.Connection{}, fmt.Errorf("a local connection can only open its configured database file")
	}
	password, err := s.openSecret(s.store.SecretForConnection(ctx, connection.OrgID, connection.ID))
	if err != nil {
		return engine.Connection{}, err
	}
	if database == "" {
		database = connection.Database
	}
	settings := engine.TLSSettings{Mode: connection.EffectiveTLSMode(), ServerName: connection.TLSServerName, CAPEM: connection.TLSCAPEM, ClientCertPEM: connection.TLSClientCertPEM}
	if connection.TLSClientKeySecret != "" {
		if settings.ClientKeyPEM, err = s.openSecret(s.store.TLSClientKeySecretForConnection(ctx, connection.OrgID, connection.ID)); err != nil {
			return engine.Connection{}, err
		}
	}
	sshConfig, err := s.sshConfigForConnection(ctx, connection)
	if err != nil {
		return engine.Connection{}, err
	}
	contacts := []string{host}
	if connection.Engine == "cassandra" && sshConfig.Host == "" {
		if nodes, nodeErr := s.store.ListConnectionNodes(ctx, connection.ID); nodeErr == nil && len(nodes) > 0 {
			contacts = contacts[:0]
			for _, node := range nodes {
				contacts = append(contacts, net.JoinHostPort(node.Host, strconv.Itoa(node.Port)))
			}
		}
	}
	return engine.Connection{ID: connection.ID, Engine: connection.Engine, Host: host, Port: port, Database: database, Username: connection.ConnectionUsername, Password: password, TLS: settings, PoolSize: s.poolSize(connection.Engine), SSH: sshConfig, ContactPoints: contacts, CassandraConsistency: connection.CassandraConsistency, CassandraPageSize: connection.CassandraPageSize, ReadOnly: connection.ReadOnly}, nil
}

func (s *Server) poolSize(engineName string) int {
	switch strings.ToLower(engineName) {
	case "postgres", "postgresql", "cockroachdb":
		return int(s.config.PostgresPoolSize)
	case "mysql", "mariadb":
		return int(s.config.MySQLPoolSize)
	case "mssql", "sqlserver":
		return int(s.config.MSSQLPoolSize)
	default:
		return 10
	}
}

// defaultStatementTimeout is how long a statement may run when neither the
// connection nor a policy sets a limit. A personal workspace runs long
// reports; a shared server keeps statements short.
func (s *Server) defaultStatementTimeout(shared time.Duration) time.Duration {
	if s.config.Shared {
		return shared
	}
	return 24 * time.Hour
}

func withConnectionTimeout(r *http.Request, connection domain.Connection, policySeconds int, fallback time.Duration) (context.Context, context.CancelFunc) {
	timeout := fallback
	if connection.QueryTimeoutSeconds > 0 {
		configured := time.Duration(connection.QueryTimeoutSeconds) * time.Second
		if configured < timeout || fallback > time.Minute {
			timeout = configured
		}
	}
	if policySeconds > 0 {
		configured := time.Duration(policySeconds) * time.Second
		if configured < timeout {
			timeout = configured
		}
	}
	return context.WithTimeout(r.Context(), timeout)
}

func (s *Server) testConnection(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	connection, err := s.store.Connection(r.Context(), r.PathValue("id"))
	if err != nil || connection.OrgID != identity.OrgID {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "connection not found")
		return
	}
	target, err := s.engineConnection(r, connection, "")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latencyMs": 0, "error": err.Error()})
		return
	}
	started := time.Now()
	ctx, cancel := withConnectionTimeout(r, connection, 0, 10*time.Second)
	defer cancel()
	err = s.engines.Test(ctx, target)
	response := map[string]any{"ok": err == nil, "latencyMs": time.Since(started).Milliseconds()}
	if err != nil {
		response["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

type sshHostKeyInput struct {
	SSHHost       string `json:"sshHost"`
	SSHPort       int    `json:"sshPort"`
	SSHUser       string `json:"sshUser"`
	SSHAuthMethod string `json:"sshAuthMethod"`
	SSHPassword   string `json:"sshPassword"`
	SSHPrivateKey string `json:"sshPrivateKey"`
	SSHPassphrase string `json:"sshPassphrase"`
}

func (s *Server) discoverSSHHostKey(w http.ResponseWriter, r *http.Request) {
	var input sshHostKeyInput
	if !decodeJSON(w, r, &input) {
		return
	}
	if strings.TrimSpace(input.SSHHost) == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "an SSH host is required")
		return
	}
	port := input.SSHPort
	if port == 0 {
		port = 22
	}
	method := strings.ToLower(strings.TrimSpace(input.SSHAuthMethod))
	if method == "" {
		method = "password"
	}
	config := engine.SSHConfig{Host: strings.TrimSpace(input.SSHHost), Port: port, User: strings.TrimSpace(input.SSHUser), AuthMethod: method, Password: input.SSHPassword, PrivateKey: input.SSHPrivateKey, Passphrase: input.SSHPassphrase}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	hostKey, err := s.engines.DiscoverHostKey(ctx, config)
	if err != nil || hostKey == "" {
		message := "the SSH server could not be reached"
		if err != nil {
			message = err.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": message})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hostKey": hostKey, "fingerprint": sshFingerprint(hostKey)})
}

func sshFingerprint(hostKey string) string {
	fields := strings.Fields(hostKey)
	if len(fields) < 2 {
		return hostKey
	}
	decoded, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return hostKey
	}
	key, err := ssh.ParsePublicKey(decoded)
	if err != nil {
		return hostKey
	}
	return ssh.FingerprintSHA256(key)
}

func (s *Server) authorizedConnection(w http.ResponseWriter, r *http.Request) (domain.Connection, bool) {
	identity := identityFromContext(r.Context())
	connection, err := s.store.Connection(r.Context(), r.PathValue("id"))
	if err != nil || connection.OrgID != identity.OrgID {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "connection not found")
		return connection, false
	}
	if _, ok := s.connectionGrant(r.Context(), identity, connection.ID); ok {
		return connection, true
	}
	writeError(w, http.StatusForbidden, "POLICY_DENIED", "role has no access to this connection")
	return connection, false
}

// engineFamily names the engines one set of document/key handlers serves.
type engineFamily struct {
	engines []string
	name    string // "a MongoDB", for "this connection is not a MongoDB connection"
}

var (
	mongoEngines         = engineFamily{engines: []string{"mongodb"}, name: "a MongoDB"}
	redisEngines         = engineFamily{engines: []string{"redis", "valkey"}, name: "a Redis or Valkey"}
	elasticsearchEngines = engineFamily{engines: []string{"elasticsearch"}, name: "an Elasticsearch"}
)

// familyConnection is authorizedConnection for a handler that serves one
// engine family: a connection of another engine gets 400 UNSUPPORTED.
func (s *Server) familyConnection(w http.ResponseWriter, r *http.Request, family engineFamily) (domain.Connection, bool) {
	connection, ok := s.authorizedConnection(w, r)
	if !ok {
		return connection, false
	}
	if !slices.Contains(family.engines, connection.Engine) {
		writeError(w, 400, "UNSUPPORTED", "this connection is not "+family.name+" connection")
		return connection, false
	}
	return connection, true
}

// connectionNameTaken checks names case-insensitively and trimmed, so
// "Prod DB" and " prod db " collide; excludeID skips the connection being
// edited. Existing duplicates saved before this check are left as-is.
func (s *Server) connectionNameTaken(ctx context.Context, orgID, name, excludeID string) (bool, error) {
	connections, err := s.store.ListConnections(ctx, orgID)
	if err != nil {
		return false, err
	}
	key := strings.ToLower(strings.TrimSpace(name))
	for _, c := range connections {
		if c.ID == excludeID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(c.Name)) == key {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) runConnectionSaveHooks(ctx context.Context, connection domain.Connection, created bool, body []byte) error {
	for _, hook := range s.connectionSaveHooks {
		if err := hook(ctx, connection, created, body); err != nil {
			return err
		}
	}
	return nil
}
