package api

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAValueSmallEnoughToReadIsLeftAlone(t *testing.T) {
	text := strings.Repeat("x", maxCellBytes)
	if got := browserValue(text); got != text {
		t.Fatalf("a value at the limit was changed")
	}
}

func TestAValueTooLargeForACellSaysHowMuchIsShown(t *testing.T) {
	text := strings.Repeat("x", 50<<20)
	got, ok := browserValue(text).(string)
	if !ok {
		t.Fatalf("a string came back as %T", browserValue(text))
	}
	if len(got) > maxCellBytes+200 {
		t.Fatalf("the clipped value is still %d bytes", len(got))
	}
	if !strings.Contains(got, "1.0 MB of 50.0 MB shown") {
		t.Fatalf("the cell does not say what it is showing: %q", got[len(got)-120:])
	}
}

func TestClippingAValueLeavesReadableText(t *testing.T) {
	// A multi-byte character straddling the cut would otherwise be halved.
	text := strings.Repeat("é", maxCellBytes)
	got := browserValue(text).(string)
	if !utf8.ValidString(got) {
		t.Fatalf("the clipped value is not valid UTF-8")
	}
}

func TestARowIsClippedValueByValue(t *testing.T) {
	row := []any{1, strings.Repeat("y", 4<<20), "short"}
	out := browserRow(row, nil)
	if out[0] != 1 || out[2] != "short" {
		t.Fatalf("a small value was changed: %v", out)
	}
	if len(out[1].(string)) > maxCellBytes+200 {
		t.Fatalf("the large value was not clipped")
	}
}

func TestSpatialCellsReadAsText(t *testing.T) {
	const point = "0101000020E61000000000000000003D400000000000804440"
	row := browserRow([]any{point, point, `\x00000000`, nil}, []string{"GEOMETRY(POINT,4326)", "TEXT", "GEOMETRY", "GIS.GEOGRAPHY"})
	want := []any{"SRID=4326;POINT(29 41)", point, `\x00000000`, nil}
	for index := range want {
		if row[index] != want[index] {
			t.Errorf("column %d: got %v, want %v", index, row[index], want[index])
		}
	}
	long := browserRow([]any{`\x` + strings.Repeat("00", 100_000)}, []string{"GEOMETRY"})[0].(string)
	if len(long) > 9000 || !strings.HasSuffix(long, readAllHint) {
		t.Errorf("a long shape was sent as %d bytes", len(long))
	}
}
