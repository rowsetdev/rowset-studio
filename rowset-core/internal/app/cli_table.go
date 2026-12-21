package app

import (
	"fmt"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Measure terminal cells, rather than bytes, so UTF-8 names align.
func printCLITable(w io.Writer, columns []string, rows [][]any) error {
	widths := make([]int, len(columns))
	headers := make([]string, len(columns))
	for i, column := range columns {
		headers[i] = terminalCell(column)
		widths[i] = ansi.StringWidth(headers[i])
	}
	cells := make([][]string, len(rows))
	for i, row := range rows {
		cells[i] = make([]string, len(columns))
		for j := range columns {
			value := "NULL"
			if j < len(row) && row[j] != nil {
				value = cliCellText(row[j])
			}
			cells[i][j] = terminalCell(value)
			widths[j] = max(widths[j], ansi.StringWidth(cells[i][j]))
		}
	}
	var output strings.Builder
	border := func() {
		output.WriteByte('+')
		for _, width := range widths {
			output.WriteString(strings.Repeat("-", width+2))
			output.WriteByte('+')
		}
		output.WriteByte('\n')
	}
	row := func(values []string) {
		output.WriteByte('|')
		for i, value := range values {
			output.WriteByte(' ')
			output.WriteString(value)
			output.WriteString(strings.Repeat(" ", widths[i]-ansi.StringWidth(value)+1))
			output.WriteByte('|')
		}
		output.WriteByte('\n')
	}
	border()
	row(headers)
	border()
	for _, values := range cells {
		row(values)
	}
	border()
	_, err := fmt.Fprint(w, output.String())
	return err
}
