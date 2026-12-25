package engine

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/spatial"
)

// ROWSET_TEST_POSTGIS_ADDR=127.0.0.1:5432 ROWSET_TEST_POSTGIS_PASSWORD=… :
// every kind of shape read as text goes back into PostGIS unchanged.
func TestLivePostGISShapesRoundTripAsText(t *testing.T) {
	address := os.Getenv("ROWSET_TEST_POSTGIS_ADDR")
	if address == "" {
		t.Skip("set ROWSET_TEST_POSTGIS_ADDR")
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portText)
	connection := Connection{ID: "postgis", Engine: "postgres", Host: host, Port: port, Database: "postgres", Username: "postgres", Password: os.Getenv("ROWSET_TEST_POSTGIS_PASSWORD")}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	manager := NewManager()
	defer manager.Close()
	if _, err := manager.Execute(ctx, connection, "CREATE EXTENSION IF NOT EXISTS postgis", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Execute(ctx, connection, "DROP TYPE IF EXISTS rowset_mood", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Execute(ctx, connection, "CREATE TYPE rowset_mood AS ENUM ('ok')", 0); err != nil {
		t.Fatal(err)
	}
	defer manager.Execute(context.Background(), connection, "DROP TYPE rowset_mood", 0)
	stream, err := manager.Query(ctx, connection, "SELECT 'SRID=4326;POINT(1 2)'::geometry(Point,4326), 'POINT(1 2)'::geography, 'ok'::rowset_mood, 1")
	if err != nil {
		t.Fatal(err)
	}
	types := strings.Join(stream.DatabaseTypes(), "|")
	stream.Close()
	if types != "GEOMETRY(POINT,4326)|GEOGRAPHY|ROWSET_MOOD|INT4" {
		t.Errorf("types: %s", types)
	}
	for _, shape := range []string{
		"SRID=4326;POINT(28.979530123456789 41.015137)", "POINT(1 2 3)", "POINTM(1 2 3)", "POINT(1 2 3 4)", "POINT(1e-300 1.7976931348623157e308)", "POINT EMPTY",
		"LINESTRING(0 0,1 1)", "LINESTRING EMPTY", "SRID=3857;POLYGON((0 0,4 0,4 4,0 0),(1 1,2 1,2 2,1 1))", "MULTIPOINT((0 0),(1 1))", "MULTIPOINTM((0 0 5),(1 1 5))",
		"MULTILINESTRING((0 0,1 1),(2 2,3 3))", "MULTIPOLYGON(((0 0,1 0,1 1,0 0)),((5 5,6 5,6 6,5 5)))", "SRID=4326;GEOMETRYCOLLECTION(POINT(1 1),GEOMETRYCOLLECTION(LINESTRING(0 0,1 1)))",
		"GEOMETRYCOLLECTIONM(POINTM(1 1 9))", "GEOMETRYCOLLECTION EMPTY", "CIRCULARSTRING(0 0,1 1,2 0)", "COMPOUNDCURVE(CIRCULARSTRING(0 0,1 1,2 0),(2 0,3 0))",
		"CURVEPOLYGON(CIRCULARSTRING(0 0,2 2,4 0,2 -2,0 0),(1 0,2 0,2 1,1 0))", "MULTICURVE((0 0,1 1),CIRCULARSTRING(0 0,1 1,2 0))", "MULTISURFACE(CURVEPOLYGON(CIRCULARSTRING(0 0,2 2,4 0,2 -2,0 0)),((9 9,10 9,10 10,9 9)))",
		"POLYHEDRALSURFACE(((0 0 0,0 1 0,1 1 0,0 0 0)))", "TIN(((0 0 0,0 1 0,1 1 0,0 0 0)))", "TRIANGLE((0 0,0 1,1 1,0 0))",
	} {
		result, err := manager.Execute(ctx, connection, "SELECT '"+shape+"'::geometry", 0)
		if err != nil {
			t.Fatalf("%s: %v", shape, err)
		}
		text, err := spatial.FromHex(result.Rows[0][0].(string), 0)
		if err != nil {
			t.Errorf("%s: %v from %v", shape, err, result.Rows[0][0])
			continue
		}
		same, err := manager.Execute(ctx, connection, "SELECT ST_AsHEXEWKB('"+text.EWKT+"'::geometry)=ST_AsHEXEWKB('"+shape+"'::geometry)", 0)
		if err != nil || same.Rows[0][0] != true {
			t.Errorf("%s came back as %s: %v", shape, text.EWKT, err)
		}
	}
}
