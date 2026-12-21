package app

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var shellSQLWords = strings.Fields("SELECT FROM WHERE JOIN LEFT RIGHT FULL INNER OUTER CROSS ON AS AND OR NOT NULL TRUE FALSE INSERT INTO VALUES UPDATE SET DELETE CREATE ALTER DROP TABLE COLUMN INDEX UNIQUE PRIMARY KEY DEFAULT REFERENCES ADD RENAME TO WITH RECURSIVE UNION ALL DISTINCT GROUP BY ORDER ASC DESC HAVING LIMIT OFFSET RETURNING EXPLAIN ANALYZE CASE WHEN THEN ELSE END EXISTS IN IS LIKE ILIKE BETWEEN CAST COUNT SUM AVG MIN MAX COALESCE BEGIN COMMIT ROLLBACK USE SHOW DATABASES SCHEMAS TABLES IF CHECK CONSTRAINT")
var shellSGR = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
var shellPaintToken = regexp.MustCompile(`(?s)--[^\n]*|/\*.*?(?:\*/|$)|\$[A-Za-z_0-9]*\$|E?'(?:''|\\.|[^'])*(?:'|$)|"(?:""|[^"])*(?:"|$)|` + "`(?:``|[^`])*(?:`|$)" + `|\[(?:\]\]|[^\]])*(?:\]|$)|[\pL_][\pL\pN_$]*|\b[0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?`)

var shellMongoPaintToken = regexp.MustCompile(`(?s)//[^\n]*|/\*.*?(?:\*/|$)|'(?:\\.|[^'\\])*(?:'|$)|"(?:\\.|[^"\\])*(?:"|$)|[\pL_$][\pL\pN_$]*|\b[0-9]+(?:\.[0-9]+)?`)

// Paint only presentation. Editor contents, cursor offsets and submitted SQL
// never contain highlighting escapes. Byte ranges also preserve UTF-8 names.
func shellSyntaxColors(source string) []string { return shellSyntaxColorsFor("postgres", source) }

func shellSyntaxColorsFor(engineName, source string) []string {
	pattern := shellPaintToken
	words := shellSQLWords
	if engineName == "mongodb" {
		pattern = shellMongoPaintToken
		words = append(append([]string{"DB", "TRUE", "FALSE", "NULL", "OBJECTID", "ISODATE", "NUMBERLONG", "LONG", "DECIMAL128", "BINARY", "BSONREGEXP", "TIMESTAMP", "MINKEY", "MAXKEY"}, shellMongoMethods...), shellMongoChains...)
	}
	colors := make([]string, len(source))
	dollarEnd := 0
	for _, loc := range pattern.FindAllStringIndex(source, -1) {
		a, b := loc[0], loc[1]
		word := source[a:b]
		color := ""
		if a < dollarEnd {
			continue
		}
		switch {
		case strings.HasPrefix(word, "--"), strings.HasPrefix(word, "/*"), strings.HasPrefix(word, "//"):
			color = "244"
		case word[0] == '$' && engineName != "mongodb":
			if end := strings.Index(source[b:], word); end >= 0 {
				b += end + len(word)
			} else {
				b = len(source)
			}
			dollarEnd = b
			color = "114"
		case word[0] == '\'' || strings.HasPrefix(word, "E'") || engineName == "mongodb" && word[0] == '"':
			color = "114"
		case strings.ContainsRune("\"`[", rune(word[0])):
			color = "117"
		case word[0] >= '0' && word[0] <= '9':
			color = "215"
		default:
			upper := strings.ToUpper(word)
			for _, keyword := range words {
				if upper == strings.ToUpper(keyword) {
					color = "141"
					break
				}
			}
		}
		for i := a; i < b; i++ {
			colors[i] = color
		}
	}
	return colors
}

func shellHighlightEditor(view, source string, promptWidth int) string {
	return shellHighlightEditorColors(view, source, promptWidth, shellSyntaxColors(source))
}

func shellHighlightEditorColors(view, source string, promptWidth int, colors []string) string {
	// Respect the renderer's detection, including NO_COLOR and plain output.
	if !strings.Contains(lipgloss.NewStyle().Foreground(lipgloss.Color("141")).Render("x"), "\x1b[") {
		return view
	}
	lines := strings.Split(view, "\n")
	offset := 0
	for i, line := range lines {
		prompt := ansi.Cut(line, 0, promptWidth)
		body := ansi.Cut(line, promptWidth, ansi.StringWidth(line))
		plain := strings.TrimRightFunc(ansi.Strip(body), unicode.IsSpace)
		if plain == "" {
			continue
		}
		found := strings.Index(source[offset:], plain)
		if found < 0 {
			continue
		} // A clipped viewport must never alter the editor layout.
		at := offset + found
		offset = at + len(plain)
		var out strings.Builder
		pos := 0
		for len(body) > 0 {
			if loc := shellLeadingSGR(body); loc > 0 {
				out.WriteString(body[:loc])
				body = body[loc:]
				continue
			}
			_, n := utf8.DecodeRuneInString(body)
			color := ""
			if pos < len(plain) && at+pos < len(colors) {
				color = colors[at+pos]
			}
			if color != "" {
				out.WriteString("\x1b[38;5;" + color + "m")
			}
			out.WriteString(body[:n])
			if color != "" {
				out.WriteString("\x1b[39m")
			}
			body = body[n:]
			pos += n
		}
		lines[i] = prompt + out.String()
	}
	return strings.Join(lines, "\n")
}

func shellLeadingSGR(body string) int {
	if !strings.HasPrefix(body, "\x1b[") {
		return 0
	}
	if loc := shellSGR.FindStringIndex(body); loc != nil && loc[0] == 0 {
		return loc[1]
	}
	return 0
}
