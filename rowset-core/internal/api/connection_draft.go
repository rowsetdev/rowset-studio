package api

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
)

// testConnectionDraft tries the connection form as it is filled in, before
// it is saved. Nothing is stored. With ?id= the form edits that connection,
// and a secret left blank is the stored one, as saving would keep it.
func (s *Server) testConnectionDraft(w http.ResponseWriter, r *http.Request) {
	identity := identityFromContext(r.Context())
	var input connectionInput
	_, ok := s.decodeConnectionInput(w, r, &input)
	if !ok {
		return
	}
	// The name is not needed to connect.
	if strings.TrimSpace(input.Name) == "" {
		input.Name = "draft"
	}
	var existing *domain.Connection
	stored := engine.Connection{}
	if saved := r.URL.Query().Get("id"); saved != "" {
		connection, err := s.store.Connection(r.Context(), saved)
		if err != nil || connection.OrgID != identity.OrgID {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "connection not found")
			return
		}
		if stored, err = s.engineConnection(r, connection, ""); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latencyMs": 0, "error": err.Error()})
			return
		}
		existing = &connection
	}
	connection, nodes, message := normalizeConnectionInput(input, existing, identity.OrgID)
	if message != "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", message)
		return
	}
	target := engine.Connection{ID: "draft-" + id.New(), Engine: connection.Engine, Host: connection.Host, Port: connection.Port, Database: connection.Database, Username: connection.ConnectionUsername, Password: input.Password, PoolSize: 1, CassandraConsistency: connection.CassandraConsistency, CassandraPageSize: connection.CassandraPageSize, ReadOnly: connection.ReadOnly}
	if target.Password == "" {
		target.Password = stored.Password
	}
	target.TLS = engine.TLSSettings{Mode: connection.EffectiveTLSMode(), ServerName: connection.TLSServerName, CAPEM: connection.TLSCAPEM, ClientCertPEM: connection.TLSClientCertPEM, ClientKeyPEM: draftSecret(input.TLSClientKey, stored.TLS.ClientKeyPEM)}
	target.ContactPoints = []string{connection.Host}
	if connection.SSHHost != "" {
		target.SSH = engine.SSHConfig{Host: connection.SSHHost, Port: connection.SSHPort, User: connection.SSHUser, AuthMethod: connection.SSHAuthMethod, KnownHost: connection.SSHKnownHost}
		if connection.SSHAuthMethod == "key" {
			target.SSH.PrivateKey = draftSecret(input.SSHPrivateKey, stored.SSH.PrivateKey)
			target.SSH.Passphrase = draftSecret(input.SSHPassphrase, stored.SSH.Passphrase)
		} else {
			target.SSH.Password = draftSecret(input.SSHPassword, stored.SSH.Password)
		}
	} else if connection.Engine == "cassandra" && len(nodes) > 0 {
		target.ContactPoints = nil
		for _, node := range nodes {
			target.ContactPoints = append(target.ContactPoints, net.JoinHostPort(node.Host, strconv.Itoa(node.Port)))
		}
	}
	defer func() { _ = s.engines.Invalidate(target.ID) }()
	ctx, cancel := withConnectionTimeout(r, connection, 0, 10*time.Second)
	defer cancel()
	started := time.Now()
	err := s.engines.Test(ctx, target)
	response := map[string]any{"ok": err == nil, "latencyMs": time.Since(started).Milliseconds()}
	if err != nil {
		response["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

// draftSecret is what saving would keep: nil the stored value, else the new.
func draftSecret(input *string, stored string) string {
	if input == nil {
		return stored
	}
	return strings.TrimSpace(*input)
}
