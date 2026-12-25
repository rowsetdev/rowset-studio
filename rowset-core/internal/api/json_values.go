package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/spatial"
)

// maxCellBytes is how much of a single value the browser is sent. A grid cell
// shows a line of text, so nothing near this is readable in one; what a value
// this large costs is memory. One 50 MB cell took the server from 39 MB
// resident to 339 MB, because the value is copied again as it is encoded and
// again as it is written, and a column of documents or blobs returns one per
// row. The whole value is still there to export, or to select a part of.
const maxCellBytes = 1 << 20

// Only the browser transport converts unsafe integers. Other transports keep
// the driver's typed values. Decimal driver strings are already lossless.
func browserValue(value any) any {
	const safe = 9007199254740991
	switch v := value.(type) {
	case int64:
		if v > safe || v < -safe {
			return strconv.FormatInt(v, 10)
		}
	case uint64:
		if v > safe {
			return strconv.FormatUint(v, 10)
		}
	case json.Number:
		return string(v)
	case string:
		return clipCell(v)
	}
	return value
}

// clipCell shortens a value too large to read in a cell, and says so in the
// cell rather than leaving a value that looks complete.
func clipCell(text string) string { return clipText(text, maxCellBytes) }

// readAllHint ends every shortened value. Studio recognises a value it must
// not write back by it (cellText.ts).
const readAllHint = " Export the table, or select a part of this value, to read all of it."

func clipText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	// Cut on a character boundary, so what is shown is still valid UTF-8.
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("\n... %s of %s shown."+readAllHint, byteSize(cut), byteSize(len(text)))
}

// byteSize names a size the way a file manager does.
func byteSize(count int) string {
	switch {
	case count >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(count)/(1<<30))
	case count >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(count)/(1<<20))
	case count >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(count)/(1<<10))
	default:
		return fmt.Sprintf("%d bytes", count)
	}
}

func browserRow(row []any, types []string) []any {
	result := make([]any, len(row))
	for i, value := range row {
		if text, ok := value.(string); ok && i < len(types) && isSpatial(types[i]) {
			result[i] = spatialCell(text)
			continue
		}
		result[i] = browserValue(value)
	}
	return result
}

// maxSpatialBytes is how much of one shape the browser is sent. A coastline
// has tens of thousands of points nobody reads in a cell, and a thousand of
// them made a 300 MB result.
const maxSpatialBytes = 8 << 10

// isSpatial recognises a geometry or geography column by its type, which may
// be qualified and carry a shape and a reference system:
// GEOMETRY, GIS.GEOGRAPHY(POINT,4326).
func isSpatial(databaseType string) bool {
	name, _, _ := strings.Cut(databaseType, "(")
	name = name[strings.LastIndexByte(name, '.')+1:]
	return strings.EqualFold(name, "GEOMETRY") || strings.EqualFold(name, "GEOGRAPHY")
}

// spatialCell shows a PostGIS shape as EWKT, which PostGIS reads back into the
// same shape. Anything else, such as the bytes MySQL and SQL Server send or a
// value an extension rewrote, stays as it is. Exports, row backups and
// scheduled files read the rows before this and keep the stored form.
func spatialCell(text string) string {
	shape, err := spatial.FromHex(text, maxSpatialBytes)
	switch {
	case err != nil:
		return clipText(text, maxSpatialBytes)
	case shape.Shortened:
		return shape.EWKT + fmt.Sprintf("\n... %s of a shape with %d points shown."+readAllHint, byteSize(len(shape.EWKT)), shape.Points)
	}
	return shape.EWKT
}
