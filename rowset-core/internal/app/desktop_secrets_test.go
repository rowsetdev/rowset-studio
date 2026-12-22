package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memorySecretStore struct {
	entries map[string]string
	broken  bool
}

func (m *memorySecretStore) Get(account string) (string, error) {
	if m.broken {
		return "", errors.New("no secret service")
	}
	value, ok := m.entries[account]
	if !ok {
		return "", errSecretNotFound
	}
	return value, nil
}

func (m *memorySecretStore) Set(account, value string) error {
	if m.broken {
		return errors.New("no secret service")
	}
	m.entries[account] = value
	return nil
}

func (m *memorySecretStore) Delete(account string) error {
	delete(m.entries, account)
	return nil
}

// useMemorySecretStore keeps every test away from the real keychain.
func useMemorySecretStore(t *testing.T) *memorySecretStore {
	t.Helper()
	store := &memorySecretStore{entries: map[string]string{}}
	previous := desktopSecretStore
	desktopSecretStore = store
	t.Cleanup(func() { desktopSecretStore = previous })
	t.Setenv(secretStoreEnv, "")
	return store
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var desktopBase = []string{"ROWSET_ENV=production", "ROWSET_BIND_HOST=127.0.0.1"}

func TestNewDesktopKeysGoToTheKeychainNotTheFile(t *testing.T) {
	store := useMemorySecretStore(t)
	path := filepath.Join(t.TempDir(), "rowset-community.env")
	if err := newDesktopConfig(path, desktopBase); err != nil {
		t.Fatal(err)
	}
	text := fileText(t, path)
	if strings.Contains(text, "ROWSET_ENC_KEY") || strings.Contains(text, "ROWSET_JWT_SECRET") || !strings.Contains(text, keychainIDKey+"=") || !strings.Contains(text, "ROWSET_ENV=production") {
		t.Fatalf("file: %s", text)
	}
	secrets, err := loadDesktopSecrets(path)
	if err != nil || len(secrets["ROWSET_ENC_KEY"]) < 40 || len(secrets["ROWSET_JWT_SECRET"]) != 64 || len(store.entries) != 1 {
		t.Fatalf("secrets %v %v, store %v", secrets, err, store.entries)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
}

func TestExistingDesktopKeysMoveToTheKeychainAndBack(t *testing.T) {
	store := useMemorySecretStore(t)
	path := filepath.Join(t.TempDir(), "rowset-community.env")
	original := "ROWSET_ENV=production\n# kept comment\nROWSET_JWT_SECRET=" + strings.Repeat("a", 64) + "\nROWSET_ENC_KEY=key-one\nROWSET_DB_PATH=/data/db\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	secrets, err := loadDesktopSecrets(path)
	if err != nil || secrets["ROWSET_ENC_KEY"] != "key-one" {
		t.Fatalf("first start: %v %v", secrets, err)
	}
	text := fileText(t, path)
	if strings.Contains(text, "key-one") || strings.Contains(text, "aaaa") || !strings.Contains(text, "# kept comment") || !strings.Contains(text, "ROWSET_DB_PATH=/data/db") || len(store.entries) != 1 {
		t.Fatalf("after the move: %s %v", text, store.entries)
	}
	// Second start reads the keychain.
	secrets, err = loadDesktopSecrets(path)
	if err != nil || secrets["ROWSET_ENC_KEY"] != "key-one" || secrets["ROWSET_JWT_SECRET"] != strings.Repeat("a", 64) {
		t.Fatalf("second start: %v %v", secrets, err)
	}
	// ROWSET_SECRET_STORE=file puts them back in the file, for a downgrade.
	t.Setenv(secretStoreEnv, "file")
	if secrets, err = loadDesktopSecrets(path); err != nil || secrets["ROWSET_ENC_KEY"] != "key-one" {
		t.Fatalf("back to file: %v %v", secrets, err)
	}
	text = fileText(t, path)
	if !strings.Contains(text, "ROWSET_ENC_KEY=key-one") || strings.Contains(text, keychainIDKey) || len(store.entries) != 0 {
		t.Fatalf("file after moving back: %s %v", text, store.entries)
	}
}

func TestDesktopKeysStayInTheFileWithoutAKeychain(t *testing.T) {
	store := useMemorySecretStore(t)
	store.broken = true
	path := filepath.Join(t.TempDir(), "rowset-community.env")
	if err := newDesktopConfig(path, desktopBase); err != nil {
		t.Fatal(err)
	}
	secrets, err := loadDesktopSecrets(path)
	if err != nil || secrets["ROWSET_ENC_KEY"] == "" || !strings.Contains(fileText(t, path), "ROWSET_ENC_KEY="+secrets["ROWSET_ENC_KEY"]) {
		t.Fatalf("%v %v", secrets, err)
	}
}

func TestCopiedDataDirectoryWithoutItsKeychainEntryRefusesToStart(t *testing.T) {
	store := useMemorySecretStore(t)
	path := filepath.Join(t.TempDir(), "rowset-community.env")
	if err := newDesktopConfig(path, desktopBase); err != nil {
		t.Fatal(err)
	}
	store.entries = map[string]string{}
	if _, err := loadDesktopSecrets(path); err == nil || !strings.Contains(err.Error(), "not in this computer's keychain") {
		t.Fatalf("want a clear refusal, got %v", err)
	}
	if err := os.WriteFile(path, []byte("ROWSET_ENV=production\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDesktopSecrets(path); err == nil {
		t.Fatal("a file with no key and no id must not start")
	}
}
