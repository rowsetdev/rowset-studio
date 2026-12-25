package api

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/domain"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
	"github.com/rowsetdev/rowset-studio/rowset-core/internal/id"
)

// fillStoredSecrets puts the stored value wherever the form left a secret
// alone: a blank password, and a key or passphrase that was not sent.
func fillStoredSecrets(input *connectionInput, stored engine.Connection) {
	username := strings.TrimSpace(input.ConnectionUsername + input.TechnicalUsername)
	if input.Password == "" && (username != "" || !strings.EqualFold(strings.TrimSpace(input.Engine), "mongodb")) {
		input.Password = stored.Password
	}
	keep := func(field **string, value string) {
		if *field == nil && value != "" {
			*field = &value
		}
	}
	if input.TLSClientCertPEM != nil && strings.TrimSpace(*input.TLSClientCertPEM) != "" {
		keep(&input.TLSClientKey, stored.TLS.ClientKeyPEM)
	}
	keep(&input.SSHPassword, stored.SSH.Password)
	keep(&input.SSHPrivateKey, stored.SSH.PrivateKey)
	keep(&input.SSHPassphrase, stored.SSH.Passphrase)
	// The nodes are new rows; the form still carries the original's ids.
	if input.Nodes != nil {
		nodes := slices.Clone(*input.Nodes)
		for index := range nodes {
			nodes[index].ID = nil
		}
		input.Nodes = &nodes
	}
}

func (s *Server) sshConfigForConnection(ctx context.Context, connection domain.Connection) (engine.SSHConfig, error) {
	if connection.SSHHost == "" {
		return engine.SSHConfig{}, nil
	}
	config := engine.SSHConfig{Host: connection.SSHHost, Port: connection.SSHPort, User: connection.SSHUser, AuthMethod: connection.SSHAuthMethod, KnownHost: connection.SSHKnownHost}
	if connection.SSHSecretID != "" {
		secret, err := s.openSecret(s.store.SSHSecretForConnection(ctx, connection.OrgID, connection.ID))
		if err != nil {
			return engine.SSHConfig{}, err
		}
		if connection.SSHAuthMethod == "key" {
			config.PrivateKey = secret
		} else {
			config.Password = secret
		}
	}
	if connection.SSHPassphraseSecretID != "" {
		secret, err := s.openSecret(s.store.SSHPassphraseSecretForConnection(ctx, connection.OrgID, connection.ID))
		if err != nil {
			return engine.SSHConfig{}, err
		}
		config.Passphrase = secret
	}
	return config, nil
}

// applySSHSecrets stores the SSH credentials a request brings. It returns the
// secrets this request created and the stored ones they replaced, which the
// caller deletes only after a successful save.
func (s *Server) applySSHSecrets(w http.ResponseWriter, r *http.Request, input connectionInput, connection *domain.Connection, existing *domain.Connection) (created, replaced []string, ok bool) {
	if connection.SSHHost == "" {
		if existing != nil {
			for _, secretID := range []string{existing.SSHSecretID, existing.SSHPassphraseSecretID} {
				if secretID != "" {
					replaced = append(replaced, secretID)
				}
			}
		}
		connection.SSHSecretID, connection.SSHPassphraseSecretID = "", ""
		return nil, replaced, true
	}
	credential := input.SSHPassword
	if connection.SSHAuthMethod == "key" {
		credential = input.SSHPrivateKey
	}
	if credential != nil && strings.TrimSpace(*credential) != "" {
		newID, done := s.storeSecret(w, r, strings.TrimSpace(*credential))
		if !done {
			return created, nil, false
		}
		created = append(created, newID)
		if connection.SSHSecretID != "" {
			replaced = append(replaced, connection.SSHSecretID)
		}
		connection.SSHSecretID = newID
	} else if credential != nil {
		if connection.SSHSecretID != "" {
			replaced = append(replaced, connection.SSHSecretID)
		}
		connection.SSHSecretID = ""
	}
	if connection.SSHSecretID == "" {
		s.rollbackSecrets(r, created)
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "an SSH tunnel needs a password or a private key")
		return nil, nil, false
	}
	if input.SSHPassphrase != nil && strings.TrimSpace(*input.SSHPassphrase) != "" {
		newID, done := s.storeSecret(w, r, strings.TrimSpace(*input.SSHPassphrase))
		if !done {
			s.rollbackSecrets(r, created)
			return nil, nil, false
		}
		created = append(created, newID)
		if connection.SSHPassphraseSecretID != "" {
			replaced = append(replaced, connection.SSHPassphraseSecretID)
		}
		connection.SSHPassphraseSecretID = newID
	} else if input.SSHPassphrase != nil || connection.SSHAuthMethod != "key" {
		if connection.SSHPassphraseSecretID != "" {
			replaced = append(replaced, connection.SSHPassphraseSecretID)
		}
		connection.SSHPassphraseSecretID = ""
	}
	return created, replaced, true
}

// storeSecret encrypts a value and stores it, returning the id it is kept
// under; on failure the error response has been written.
func (s *Server) storeSecret(w http.ResponseWriter, r *http.Request, value string) (string, bool) {
	ciphertext, nonce, err := s.vault.Encrypt([]byte(value))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "secret encryption failed")
		return "", false
	}
	secret := domain.Secret{ID: id.New(), Ciphertext: ciphertext, Nonce: nonce}
	if err := s.store.CreateSecret(r.Context(), secret); err != nil {
		writeStoreError(w, err)
		return "", false
	}
	return secret.ID, true
}

// openSecret decrypts a secret as the store returned it.
func (s *Server) openSecret(secret domain.Secret, err error) (string, error) {
	if err != nil {
		return "", err
	}
	plain, err := s.vault.Decrypt(secret.Ciphertext, secret.Nonce)
	return string(plain), err
}

func (s *Server) rollbackSecrets(r *http.Request, ids []string) {
	for _, secretID := range ids {
		if secretID != "" {
			_ = s.store.DeleteSecret(r.Context(), secretID)
		}
	}
}

// applyTLSClientKey validates the client certificate/key pair and stores a
// replacement key. It returns the secret this request created and the stored
// secret it replaced, which the caller deletes only after a successful save.
func (s *Server) applyTLSClientKey(w http.ResponseWriter, r *http.Request, input connectionInput, connection *domain.Connection, existing *domain.Connection) (created, replaced string, ok bool) {
	keyPEM := ""
	switch {
	case input.TLSClientKey != nil && strings.TrimSpace(*input.TLSClientKey) != "":
		keyPEM = strings.TrimSpace(*input.TLSClientKey)
	case input.TLSClientKey != nil:
		replaced, connection.TLSClientKeySecret = connection.TLSClientKeySecret, ""
	case connection.TLSClientKeySecret != "" && existing != nil:
		var err error
		if keyPEM, err = s.openSecret(s.store.TLSClientKeySecretForConnection(r.Context(), existing.OrgID, existing.ID)); err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "stored TLS client key is unreadable")
			return "", "", false
		}
	}
	if (connection.TLSClientCertPEM == "") != (keyPEM == "") {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "TLS client certificate and private key must be provided together")
		return "", "", false
	}
	if keyPEM != "" {
		if err := engine.ValidateTLSSettings(engine.TLSSettings{Mode: engine.TLSRequire, ClientCertPEM: connection.TLSClientCertPEM, ClientKeyPEM: keyPEM}); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return "", "", false
		}
	}
	if input.TLSClientKey == nil || keyPEM == "" {
		return "", replaced, true
	}
	if created, ok = s.storeSecret(w, r, keyPEM); !ok {
		return "", "", false
	}
	replaced, connection.TLSClientKeySecret = connection.TLSClientKeySecret, created
	return created, replaced, true
}
