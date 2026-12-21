package api

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// Let isolated live fixtures use free ports without connecting to a person's
// existing database at the default demo port.
func liveSQLPort(t *testing.T, name string, fallback int) int {
	t.Helper()
	if name == "sqlserver" {
		name = "mssql"
	}
	key := "ROWSET_MATRIX_" + strings.ToUpper(name) + "_PORT"
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		t.Fatalf("invalid %s: %q", key, value)
	}
	return port
}
