package spatial

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"strings"
	"testing"
)

func line(points int) string {
	data := []byte{1}
	data = binary.LittleEndian.AppendUint32(data, 2)
	data = binary.LittleEndian.AppendUint32(data, uint32(points))
	for index := range points {
		data = binary.LittleEndian.AppendUint64(data, math.Float64bits(float64(index)+0.5))
		data = binary.LittleEndian.AppendUint64(data, math.Float64bits(-1))
	}
	return hex.EncodeToString(data)
}

func TestFromHexWritesEWKT(t *testing.T) {
	for want, value := range map[string]string{
		"SRID=4326;POINT(29 41)":         "0101000020E61000000000000000003D400000000000804440",
		"POINT(1 2)":                     "0101000000000000000000F03F0000000000000040",
		"POINT(1 2 3)":                   "0101000080000000000000F03F00000000000000400000000000000840",
		"POINTM(1 2 3)":                  "0101000040000000000000F03F00000000000000400000000000000840",
		"POINT EMPTY":                    "0101000000000000000000F87F000000000000F87F",
		"LINESTRING(0.5 -1,1.5 -1)":      line(2),
		"LINESTRING EMPTY":               line(0),
		"MULTIPOINT(1 2)":                "010400000001000000" + "0101000000000000000000F03F0000000000000040",
		"GEOMETRYCOLLECTION(POINT(1 2))": "010700000001000000" + "0101000000000000000000F03F0000000000000040",
		"POINT(1e+20 0)":                 "0101000000408CB5781DAF15440000000000000000",
	} {
		got, err := FromHex(value, 0)
		if want == "MULTIPOINT(1 2)" {
			want = "MULTIPOINT((1 2))"
		}
		if err != nil || got.EWKT != want || got.Shortened {
			t.Errorf("%s: got %+v, %v; want %s", value, got, err, want)
		}
	}
}

func TestFromHexStopsWritingAtTheLimitAndCountsEveryPoint(t *testing.T) {
	got, err := FromHex(line(10000), 200)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Shortened || got.Points != 10000 || len(got.EWKT) > 260 || !strings.HasPrefix(got.EWKT, "LINESTRING(0.5 -1,") {
		t.Fatalf("got %d bytes, %d points, shortened %t", len(got.EWKT), got.Points, got.Shortened)
	}
}

func TestFromHexRejectsWhatIsNotAShape(t *testing.T) {
	nested := strings.Repeat("010700000001000000", 100) + "0101000000000000000000F03F0000000000000040"
	for name, value := range map[string]string{
		"empty": "", "text": "hello", "odd": "010", "unknown type": "0163000000", "cut short": line(3)[:60],
		"trailing bytes": line(1) + "00", "impossible count": "0102000000FFFFFFFF", "nested too deep": nested,
	} {
		if got, err := FromHex(value, 0); err == nil {
			t.Errorf("%s: accepted as %q", name, got.EWKT)
		}
	}
}

func FuzzFromHex(f *testing.F) {
	f.Add("0101000020E61000000000000000003D400000000000804440")
	f.Add(line(3))
	f.Fuzz(func(t *testing.T, value string) { _, _ = FromHex(value, 100) })
}
