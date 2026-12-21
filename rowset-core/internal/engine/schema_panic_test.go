package engine

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
)

type panickingDriver struct{}

func (panickingDriver) Open(string) (driver.Conn, error) { return panickingConn{}, nil }

type panickingConn struct{}

func (panickingConn) Prepare(string) (driver.Stmt, error) { panic("driver bug") }
func (panickingConn) Close() error                        { return nil }
func (panickingConn) Begin() (driver.Tx, error)           { panic("driver bug") }

func init() { sql.Register("rowset-panicking", panickingDriver{}) }

func TestSchemaMetadataPanicBecomesAWarning(t *testing.T) {
	db, err := sql.Open("rowset-panicking", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	enrichments := loadSchemaEnrichments(context.Background(), db, "mysql", true)
	seen := map[string]bool{}
	for range 7 {
		enrichment := <-enrichments
		// MySQL has no sequences, so that read never reaches the driver.
		if enrichment.name == "sequences" && enrichment.err == nil {
			seen[enrichment.name] = true
			continue
		}
		if enrichment.err == nil || !strings.Contains(enrichment.err.Error(), "driver bug") {
			t.Fatalf("%s: %v", enrichment.name, enrichment.err)
		}
		seen[enrichment.name] = true
	}
	if len(seen) != 7 {
		t.Fatalf("kinds reported: %v", seen)
	}
}
