package flow

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Broken is a line of a file that does not fit the table.
type Broken struct {
	Line   int
	Reason string
	Raw    string
}

// win1252 maps the bytes 0x80 to 0x9f, which are letters and signs in Windows files and nothing in Latin-1.
var win1252 = []rune("€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ")

// Decode turns the bytes of a file into text and says which character set it found.
func Decode(b []byte, set string) (string, string, error) {
	switch {
	case bytes.HasPrefix(b, []byte("PK\x03\x04")):
		return "", "", bad("This is a packed file, such as an Excel workbook or a Word document. Save it as CSV or as plain text first.")
	case bytes.HasPrefix(b, []byte("%PDF")):
		return "", "", bad("This is a PDF. Save its text as a text file first.")
	case bytes.HasPrefix(b, []byte("\xd0\xcf\x11\xe0")):
		return "", "", bad("This is an old Office file. Save it as CSV or as plain text first.")
	}
	if set == "" || set == "auto" {
		switch {
		case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
			set = "utf-8"
		case bytes.HasPrefix(b, []byte("\xff\xfe")):
			set = "utf-16le"
		case bytes.HasPrefix(b, []byte("\xfe\xff")):
			set = "utf-16be"
		case utf8.Valid(b):
			set = "utf-8"
		default:
			set = "windows-1252"
		}
		if n := len(b) &^ 1; set == "utf-8" && n > 3 {
			odd, even := 0, 0
			for i := 0; i < min(n, 4000); i += 2 {
				if b[i] == 0 {
					even++
				}
				if b[i+1] == 0 {
					odd++
				}
			}
			switch half := min(n, 4000) / 5; {
			case odd > half && even == 0:
				set = "utf-16le"
			case even > half && odd == 0:
				set = "utf-16be"
			}
		}
	}
	s := ""
	switch set {
	case "utf-8":
		if s = strings.TrimPrefix(string(b), "\ufeff"); !utf8.ValidString(s) {
			return "", "", bad("The file is not valid UTF-8. Choose another character set, or let the block find it.")
		}
	case "utf-16le", "utf-16be":
		if len(b)%2 == 1 {
			return "", "", bad("The file ends in the middle of a letter. It was probably cut off.")
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			if set == "utf-16le" {
				u[i] = binary.LittleEndian.Uint16(b[2*i:])
			} else {
				u[i] = binary.BigEndian.Uint16(b[2*i:])
			}
		}
		s = strings.TrimPrefix(string(utf16.Decode(u)), "\ufeff")
	case "windows-1252":
		var sb strings.Builder
		sb.Grow(len(b) + len(b)/8)
		for _, c := range b {
			if c >= 0x80 && c < 0xa0 {
				sb.WriteRune(win1252[c-0x80])
			} else {
				sb.WriteRune(rune(c))
			}
		}
		s = sb.String()
	default:
		return "", "", bad("The character set “%s” is not known.", clip(set, 30))
	}
	if strings.ContainsRune(s, 0) {
		return "", "", bad("This does not look like a text file. It contains zero bytes.")
	}
	return s, set, nil
}

var separators = map[string]byte{"comma": ',', "semicolon": ';', "tab": '\t', "bar": '|'}

// findSeparator looks at the first lines and takes the sign that splits them into the same number of cells.
func findSeparator(s string) byte {
	best, score := byte(','), 0
	for _, c := range []byte{',', ';', '\t', '|'} {
		counts, n, quoted := []int{}, 0, false
		for i := 0; i < len(s) && i < 64<<10 && len(counts) < 20; i++ {
			switch {
			case s[i] == '"':
				quoted = !quoted
			case quoted:
			case s[i] == c:
				n++
			case s[i] == '\n':
				counts = append(counts, n)
				n = 0
			}
		}
		if n > 0 || len(counts) == 0 {
			counts = append(counts, n)
		}
		same := 0
		for _, x := range counts {
			if x == counts[0] && x > 0 {
				same++
			}
		}
		if v := same*1000 + min(counts[0], 900); same > 0 && v > score {
			best, score = c, v
		}
	}
	return best
}

// CSVOptions says how a file is to be read.
type CSVOptions struct {
	Separator string // auto, comma, semicolon, tab, bar
	NoHeader  bool
	Uneven    string // stop, aside, fill
}

// ReadCSV reads a table. It does not guess about damage: lines that do not fit are named with their number.
func ReadCSV(s string, o CSVOptions) (*Grid, []Broken, error) {
	sep, ok := separators[o.Separator]
	if !ok {
		sep = findSeparator(s)
	}
	g, out := &Grid{}, []Broken{}
	line, at, cells := 1, 0, 0
	for at < len(s) {
		start, from := line, at
		var row []string
		var problem string
		var quoteAt int
		for {
			cell := ""
			if at < len(s) && s[at] == '"' {
				quoteAt = line
				at++
				var sb strings.Builder
				closed := false
				for at < len(s) {
					if s[at] == '"' {
						if at+1 < len(s) && s[at+1] == '"' {
							sb.WriteByte('"')
							at += 2
							continue
						}
						at++
						closed = true
						break
					}
					if s[at] == '\n' {
						line++
					}
					sb.WriteByte(s[at])
					at++
				}
				if !closed {
					return nil, nil, bad("The quote that begins in line %d is never closed, so it is not clear where the cell ends.", quoteAt)
				}
				rest := at
				for at < len(s) && s[at] != sep && s[at] != '\n' && s[at] != '\r' {
					at++
				}
				if strings.TrimSpace(s[rest:at]) != "" {
					problem = "there is text after a closing quote"
				}
				cell = strings.ReplaceAll(sb.String(), "\r\n", "\n")
			} else {
				b := at
				for at < len(s) && s[at] != sep && s[at] != '\n' && s[at] != '\r' {
					at++
				}
				cell = s[b:at]
			}
			row = append(row, cell)
			if len(row) > MaxCols {
				return nil, nil, bad("Line %d has more than %d cells.", start, MaxCols)
			}
			if at < len(s) && s[at] == sep {
				at++
				continue
			}
			break
		}
		end := at
		if at < len(s) && s[at] == '\r' {
			at++
		}
		if at < len(s) && s[at] == '\n' {
			at++
		}
		line++
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" {
			continue
		}
		if g.Cols == nil {
			if o.NoHeader {
				for i := range row {
					g.Cols = append(g.Cols, fmt.Sprintf("Column %d", i+1))
				}
			} else {
				g.Cols = heads(row)
				continue
			}
		}
		if problem == "" && len(row) != len(g.Cols) {
			problem = fmt.Sprintf("it has %d cells, but the table has %d columns", len(row), len(g.Cols))
			if o.Uneven == "fill" {
				if len(row) > len(g.Cols) && strings.TrimSpace(strings.Join(row[len(g.Cols):], "")) == "" {
					row = row[:len(g.Cols)]
				}
				for len(row) < len(g.Cols) {
					row = append(row, "")
				}
				if len(row) == len(g.Cols) {
					problem = ""
				}
			}
		}
		if problem != "" {
			if o.Uneven != "aside" {
				return nil, nil, bad("Line %d does not fit: %s.", start, problem)
			}
			if len(out) >= 10_000 {
				return nil, nil, bad("More than 10,000 lines of the file do not fit. Check the separator.")
			}
			out = append(out, Broken{start, problem, clip(s[from:end], 500)})
			continue
		}
		if cells += len(row); len(g.Rows) >= MaxRows || cells > MaxCells {
			return nil, nil, bad("The file is too large: a table can have up to 100,000 rows and a million cells.")
		}
		g.Rows = append(g.Rows, row)
	}
	if g.Cols == nil {
		return nil, nil, bad("The file is empty.")
	}
	return g, out, nil
}

// heads makes every column name usable: not empty and not twice.
func heads(row []string) []string {
	out, seen := make([]string, len(row)), map[string]bool{}
	for i, h := range row {
		h = strings.Join(strings.Fields(h), " ")
		if h == "" {
			h = fmt.Sprintf("Column %d", i+1)
		}
		h = clip(h, 100)
		n := h
		for k := 2; seen[strings.ToLower(n)]; k++ {
			n = fmt.Sprintf("%s (%d)", h, k)
		}
		seen[strings.ToLower(n)] = true
		out[i] = n
	}
	return out
}

// Harmless stops a spreadsheet program from running the text of a cell as a formula.
func Harmless(s string) string {
	t := strings.TrimLeft(s, " \u00a0\u200b\ufeff")
	if t == "" || !strings.ContainsAny(t[:1], "=+-@\t\r|") && !strings.HasPrefix(t, "＝") && !strings.HasPrefix(t, "＋") && !strings.HasPrefix(t, "－") && !strings.HasPrefix(t, "＠") {
		return s
	}
	if _, err := ParseNumber(s); err == nil {
		return s
	}
	return "'" + s
}

// WriteCSV writes a table. With safe, cells that a spreadsheet would calculate become plain text.
func WriteCSV(g *Grid, sep byte, safe bool) []byte {
	var b bytes.Buffer
	line := func(r []string) {
		for i, c := range r {
			if i > 0 {
				b.WriteByte(sep)
			}
			if safe {
				c = Harmless(c)
			}
			if c != "" && (strings.IndexByte(c, sep) >= 0 || strings.ContainsAny(c, "\"\r\n") || c[0] == ' ' || c[len(c)-1] == ' ') || c == "" && len(r) == 1 {
				b.WriteByte('"')
				b.WriteString(strings.ReplaceAll(c, `"`, `""`))
				b.WriteByte('"')
			} else {
				b.WriteString(c)
			}
		}
		b.WriteString("\r\n")
	}
	line(g.Cols)
	for _, r := range g.Rows {
		line(r)
	}
	return b.Bytes()
}

// tidyNumber turns 1.234,50 or 1,234.50 into 1234.50, by the rule that the person chose for the whole column.
func tidyNumber(s, form string) (string, error) {
	t := strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \u00a0\u202f'’€$£", r) {
			return -1
		}
		return r
	}, s)
	if t == "" {
		return "", nil
	}
	neg := false
	if strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") {
		neg, t = true, t[1:len(t)-1]
	}
	if strings.HasSuffix(t, "-") {
		neg, t = true, t[:len(t)-1]
	}
	group, point := ",", "."
	if form == "comma" {
		group, point = ".", ","
	}
	whole, frac, has := strings.Cut(t, point)
	parts := strings.Split(whole, group)
	for i, p := range parts {
		if i > 0 && len(p) != 3 || i == 0 && len(parts) > 1 && len(strings.TrimLeft(p, "-+")) > 3 {
			return "", bad("“%s” is not a number in this form.", clip(s, 40))
		}
	}
	t = strings.Join(parts, "")
	if has {
		t += "." + frac
	}
	n, err := ParseNumber(t)
	if err != nil {
		return "", bad("“%s” is not a number in this form.", clip(s, 40))
	}
	if neg {
		n = new(big.Rat).Neg(n)
	}
	if has && len(frac) <= maxDigits/2 { // 96.40 stays 96.40
		return n.FloatString(len(frac)), nil
	}
	return Decimal(n), nil
}

// names splits a list of columns that a person typed.
func names(s string) []string {
	out := []string{}
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' }) {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}
