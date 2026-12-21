package app

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
)

// Keep the terminal's file descriptor available to Bubble Tea for raw mode
// and cancellation, while normalizing extended keyboard reports.
type shellInputFile struct {
	*os.File
	pending []byte
	pasting bool
}

func (r *shellInputFile) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	// Bubble Tea waits for this file descriptor before every Read. Never
	// read ahead into a private output buffer: the next fd wait could then
	// block even though a pasted command still has buffered bytes.
	if len(r.pending) >= len(dst) {
		n := copy(dst, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	var input [4096]byte
	n, err := r.File.Read(input[:min(len(input), len(dst)-len(r.pending))])
	r.pending = append(r.pending, input[:n]...)
	var output []byte
	for len(r.pending) > 0 {
		if bytes.HasPrefix(r.pending, []byte("\x1b[")) {
			end := 2
			for end < len(r.pending) && (r.pending[end] < 0x40 || r.pending[end] > 0x7e) {
				end++
			}
			if end == len(r.pending) && len(r.pending) < min(64, len(dst)) && err != io.EOF {
				break
			}
			if end < len(r.pending) {
				sequence := string(r.pending[:end+1])
				switch sequence {
				case "\x1b[200~":
					r.pasting = true
				case "\x1b[201~":
					r.pasting = false
				}
				replacement := sequence
				if !r.pasting {
					replacement = shellKeyboardSequence(sequence)
				}
				output = append(output, replacement...)
				r.pending = r.pending[end+1:]
				continue
			}
		}
		output = append(output, r.pending[0])
		r.pending = r.pending[1:]
	}
	n = copy(dst, output)
	return n, err
}

func shellKeyboardSequence(sequence string) string {
	var code, modifier int
	var err error
	if strings.HasSuffix(sequence, "u") {
		fields := strings.Split(strings.TrimSuffix(strings.TrimPrefix(sequence, "\x1b["), "u"), ";")
		code, err = strconv.Atoi(strings.Split(fields[0], ":")[0])
		if err != nil {
			return sequence
		}
		modifier = 1
		if len(fields) > 1 {
			event := strings.Split(fields[1], ":")
			if len(event) > 1 && event[1] == "3" {
				return ""
			}
			modifier, err = strconv.Atoi(event[0])
		}
	} else if strings.HasPrefix(sequence, "\x1b[27;") && strings.HasSuffix(sequence, "~") {
		fields := strings.Split(strings.TrimSuffix(strings.TrimPrefix(sequence, "\x1b["), "~"), ";")
		if len(fields) != 3 {
			return sequence
		}
		modifier, err = strconv.Atoi(fields[1])
		if err != nil {
			return sequence
		}
		code, err = strconv.Atoi(fields[2])
	} else {
		return sequence
	}
	if err != nil || modifier < 1 || code < 0 || code > unicode.MaxRune {
		return sequence
	}
	flags := modifier - 1
	if code == 13 && flags&1 != 0 {
		return "\x1b\r"
	} // Shift+Enter -> explicit newline.
	if code == 9 && flags&1 != 0 {
		return "\x1b[Z"
	}
	if code >= 57344 && code <= 63743 {
		return sequence
	} // Kitty function keys.
	r := rune(code)
	if flags&4 != 0 {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 1
		} else if r >= '@' && r <= '_' {
			r -= '@'
		}
	} else if flags&1 != 0 {
		r = unicode.ToUpper(r)
	}
	value := string(r)
	if flags&2 != 0 {
		value = "\x1b" + value
	}
	return value
}
