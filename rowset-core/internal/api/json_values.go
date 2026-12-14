package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"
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
func clipCell(text string) string {
	if len(text) <= maxCellBytes {
		return text
	}
	// Cut on a character boundary, so what is shown is still valid UTF-8.
	cut := maxCellBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("\n... %s of %s shown. Export the table, or select a part of this value, to read all of it.", byteSize(cut), byteSize(len(text)))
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

func browserRow(row []any) []any {
	result := make([]any, len(row))
	for i, value := range row {
		result[i] = browserValue(value)
	}
	return result
}
