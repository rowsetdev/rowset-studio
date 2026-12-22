package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

// The desktop keeps its token secret and encryption key in the operating
// system's secret store (macOS Keychain, Windows Credential Manager, Secret
// Service on Linux), so a copy of the data directory alone cannot decrypt
// the stored connection passwords. rowset-community.env holds only a
// non-secret id naming the store entry. When no secret store is reachable,
// or ROWSET_SECRET_STORE=file is set, the keys stay in the file.

const (
	keychainService = "Rowset"
	keychainIDKey   = "ROWSET_KEYCHAIN_ID"
	secretStoreEnv  = "ROWSET_SECRET_STORE"
	keychainTimeout = 15 * time.Second
	keychainAccount = "desktop-"
	secretStoreFile = "file"
)

// desktopSecretKeys are moved between the file and the secret store.
var desktopSecretKeys = []string{"ROWSET_JWT_SECRET", "ROWSET_ENC_KEY", "ROWSET_JWT_SECRET_PREVIOUS", "ROWSET_ENC_KEY_PREVIOUS"}

type secretStore interface {
	Get(account string) (string, error)
	Set(account, value string) error
	Delete(account string) error
}

var errSecretNotFound = errors.New("not found")

// desktopSecretStore is replaced in tests so they never touch the real store.
var desktopSecretStore secretStore = osSecretStore{}

type osSecretStore struct{}

func withTimeout[T any](call func() (T, error)) (T, error) {
	type outcome struct {
		value T
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		value, err := call()
		done <- outcome{value, err}
	}()
	select {
	case result := <-done:
		return result.value, result.err
	case <-time.After(keychainTimeout):
		var zero T
		return zero, errors.New("the secret store did not answer")
	}
}

func (osSecretStore) Get(account string) (string, error) {
	value, err := withTimeout(func() (string, error) { return keyring.Get(keychainService, account) })
	if errors.Is(err, keyring.ErrNotFound) {
		return "", errSecretNotFound
	}
	return value, err
}

func (osSecretStore) Set(account, value string) error {
	_, err := withTimeout(func() (struct{}, error) { return struct{}{}, keyring.Set(keychainService, account, value) })
	return err
}

func (osSecretStore) Delete(account string) error {
	_, err := withTimeout(func() (struct{}, error) { return struct{}{}, keyring.Delete(keychainService, account) })
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// newDesktopConfig writes the configuration of a new installation. Its
// fresh keys go to the secret store when one is reachable and never touch
// the disk; otherwise they are written to the file.
func newDesktopConfig(configPath string, base []string) error {
	jwt, err := randomHex(32)
	if err != nil {
		return err
	}
	enc, err := randomBase64(32)
	if err != nil {
		return err
	}
	secrets := map[string]string{"ROWSET_JWT_SECRET": jwt, "ROWSET_ENC_KEY": enc}
	if !useSecretFile() {
		id, err := storeSecrets("", secrets)
		if err == nil {
			return writePrivateConfig(configPath, append(append([]string{}, base...), keychainIDKey+"="+id))
		}
		fmt.Fprintf(os.Stderr, "Rowset: the system keychain is not available (%v); the keys are kept in %s.\n", err, configPath)
	}
	return writePrivateConfig(configPath, append(append([]string{}, base...), "ROWSET_JWT_SECRET="+jwt, "ROWSET_ENC_KEY="+enc))
}

func useSecretFile() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(secretStoreEnv)), secretStoreFile)
}

// loadDesktopSecrets returns the secret values of the installation whose
// configuration is configPath, moving them between the file and the secret
// store as ROWSET_SECRET_STORE asks. Keys found nowhere are an error: new
// keys would leave every stored password undecryptable.
func loadDesktopSecrets(configPath string) (map[string]string, error) {
	values := readEnvValues(configPath)
	inFile := map[string]string{}
	for _, key := range desktopSecretKeys {
		if value := values[key]; value != "" {
			inFile[key] = value
		}
	}
	id := values[keychainIDKey]
	useFile := useSecretFile()
	if inFile["ROWSET_ENC_KEY"] != "" {
		if useFile {
			return inFile, nil
		}
		if err := moveSecretsToStore(configPath, id, inFile); err != nil {
			fmt.Fprintf(os.Stderr, "Rowset: the system keychain is not available (%v); the keys stay in %s.\n", err, configPath)
		}
		return inFile, nil
	}
	if id == "" {
		return nil, fmt.Errorf("%s holds neither the encryption key nor %s", configPath, keychainIDKey)
	}
	raw, err := desktopSecretStore.Get(keychainAccount + id)
	if errors.Is(err, errSecretNotFound) {
		return nil, fmt.Errorf("the keys of this data directory are not in this computer's keychain (entry %q, account %q); without them the stored connection passwords cannot be decrypted. Start Rowset on the computer that created the directory, or restore its keychain", keychainService, keychainAccount+id)
	}
	if err != nil {
		return nil, fmt.Errorf("read the keys from the system keychain: %w", err)
	}
	stored := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil || stored["ROWSET_ENC_KEY"] == "" {
		return nil, errors.New("the keychain entry of this data directory is damaged")
	}
	if useFile {
		if err := rewriteDesktopConfig(configPath, stored, ""); err != nil {
			return nil, err
		}
		if err := desktopSecretStore.Delete(keychainAccount + id); err != nil {
			fmt.Fprintf(os.Stderr, "Rowset: the keys are back in %s; removing the keychain entry failed: %v\n", configPath, err)
		}
	}
	return stored, nil
}

// moveSecretsToStore saves the keys in the secret store and only then
// removes them from the file.
func moveSecretsToStore(configPath, id string, secrets map[string]string) error {
	id, err := storeSecrets(id, secrets)
	if err != nil {
		return err
	}
	return rewriteDesktopConfig(configPath, nil, id)
}

// storeSecrets saves the keys under id (a new one when empty) and reads them
// back, returning the id.
func storeSecrets(id string, secrets map[string]string) (string, error) {
	if id == "" {
		var err error
		if id, err = randomHex(16); err != nil {
			return "", err
		}
	}
	raw, err := json.Marshal(secrets)
	if err != nil {
		return "", err
	}
	if err := desktopSecretStore.Set(keychainAccount+id, string(raw)); err != nil {
		return "", err
	}
	back, err := desktopSecretStore.Get(keychainAccount + id)
	if err != nil {
		return "", err
	}
	if back != string(raw) {
		return "", errors.New("the keychain returned different keys")
	}
	return id, nil
}

// rewriteDesktopConfig keeps every line of the file except the secret keys
// and the keychain id, then appends secrets (when given) or the id.
func rewriteDesktopConfig(configPath string, secrets map[string]string, id string) error {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	drop := map[string]bool{keychainIDKey: true}
	for _, key := range desktopSecretKeys {
		drop[key] = true
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		key, _, _ := strings.Cut(strings.TrimSpace(line), "=")
		if !drop[strings.TrimSpace(key)] {
			lines = append(lines, line)
		}
	}
	for _, key := range desktopSecretKeys {
		if secrets[key] != "" {
			lines = append(lines, key+"="+secrets[key])
		}
	}
	if id != "" {
		lines = append(lines, keychainIDKey+"="+id)
	}
	return writePrivateConfig(configPath, lines)
}
