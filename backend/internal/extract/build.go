package extract

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// errFull stops a reader once the document holds Limits.MaxChars runes.
var errFull = errors.New("extract: character budget reached")

// builder collects the parts of one document within Limits.MaxChars.
type builder struct {
	lim       Limits
	parts     []Part
	used      int // runes accepted so far
	truncated bool
	full      bool
	approx    bool // Doc.Approx
}

func newBuilder(lim Limits) *builder { return &builder{lim: lim} }

// take accepts up to n more runes and returns how many fit. Once the budget
// is spent the document is marked truncated and full.
func (b *builder) take(n int) int {
	room := b.lim.MaxChars - b.used
	if n <= room {
		b.used += n
		return n
	}
	b.truncated, b.full = true, true
	room = max(room, 0)
	b.used += room
	return room
}

// fit keeps as much of s as the budget allows.
func (b *builder) fit(s string) string {
	n := runeCount(s)
	if k := b.take(n); k < n {
		return strings.TrimSpace(cutRunes(s, k))
	}
	return s
}

// text adds a heading or a paragraph of cleaned text. It returns errFull
// once the budget is spent (the part is kept, cut to fit).
func (b *builder) text(kind PartKind, level int, s string) error {
	if b.full {
		return errFull
	}
	if s == "" {
		return nil
	}
	if s = b.fit(s); s != "" {
		b.parts = append(b.parts, Part{Kind: kind, Level: level, Text: s})
	}
	if b.full {
		return errFull
	}
	return nil
}

// slide adds one slide (text and speaker notes, both cleaned).
func (b *builder) slide(text, notes, locator string) error {
	if b.full {
		return errFull
	}
	text, notes = b.fit(text), b.fit(notes)
	if text != "" || notes != "" {
		b.parts = append(b.parts, Part{Kind: Slide, Text: text, Notes: notes, Locator: locator})
	}
	if b.full {
		return errFull
	}
	return nil
}

// page adds one PDF page of cleaned text.
func (b *builder) page(text, locator string) error {
	if b.full {
		return errFull
	}
	if text == "" {
		return nil
	}
	if text = b.fit(text); text != "" {
		b.parts = append(b.parts, Part{Kind: Page, Text: text, Locator: locator})
	}
	if b.full {
		return errFull
	}
	return nil
}

// table adds a table whose cells are cleaned; rows that do not fit the
// budget are left out.
func (b *builder) table(t Part) error {
	if b.full {
		return errFull
	}
	t.Kind = Table
	if n := cellRunes(t.Header); b.take(n) < n {
		return errFull
	}
	kept := t.Rows[:0:0]
	for _, r := range t.Rows {
		if n := cellRunes(r); b.take(n) < n {
			break
		}
		kept = append(kept, r)
	}
	t.Rows = kept
	if len(t.Header) > 0 || len(t.Rows) > 0 {
		b.parts = append(b.parts, t)
	}
	if b.full {
		return errFull
	}
	return nil
}

// docTable adds a table found inside a document (Word, markdown); each
// cell is cleaned text, its paragraphs separated by a blank line.
//   - A single row or column is layout: its cells become paragraphs.
//   - A grid whose cells are all short is a Table part, first row as header.
//   - A grid with a long cell is prose laid out in cells: cutting its cells
//     would lose text, so each row becomes a paragraph of "header: value"
//     lines (the values alone when the first row is not a header).
func (b *builder) docTable(locator string, rows [][]string) error {
	cols, long := 0, false
	for _, r := range rows {
		cols = max(cols, len(r))
		for _, c := range r {
			long = long || runeCount(c) > b.lim.MaxCell
		}
	}
	if len(rows) < 2 || cols < 2 {
		for _, r := range rows {
			for _, c := range r {
				for _, para := range paragraphs(c) {
					if err := b.text(Para, 0, para); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if long {
		var header []string
		start := 0
		first := rows[0]
		if slicesAll(first, func(c string) bool { return c != "" && runeCount(c) <= 80 }) {
			for _, c := range first {
				header = append(header, oneLine(c))
			}
			start = 1
		}
		for _, r := range rows[start:] {
			var lines []string
			for i, c := range r {
				if c = oneLine(c); c == "" {
					continue
				}
				if i < len(header) && header[i] != "" {
					c = header[i] + ": " + c
				}
				lines = append(lines, c)
			}
			if err := b.text(Para, 0, strings.Join(lines, "\n")); err != nil {
				return err
			}
		}
		return nil
	}
	grid := make([][]string, 0, min(len(rows), b.lim.MaxRows+1))
	for _, r := range rows {
		if len(grid) > b.lim.MaxRows {
			b.truncated = true
			break
		}
		cells := make([]string, 0, min(len(r), b.lim.MaxCols))
		for i, c := range r {
			if i < b.lim.MaxCols {
				cells = append(cells, cell(c, b.lim.MaxCell))
			}
		}
		grid = append(grid, cells)
	}
	return b.table(Part{Locator: locator, Header: grid[0], Rows: grid[1:]})
}

func slicesAll(s []string, f func(string) bool) bool {
	for _, x := range s {
		if !f(x) {
			return false
		}
	}
	return len(s) > 0
}

// doc returns the document with its exact character count.
func (b *builder) doc() *Doc {
	d := &Doc{Parts: b.parts, Truncated: b.truncated, Approx: b.approx}
	if d.Parts == nil {
		d.Parts = []Part{}
	}
	d.Chars = CountChars(d.Parts)
	return d
}

// CountChars is the number of runes of text in parts.
func CountChars(parts []Part) int {
	n := 0
	for _, p := range parts {
		n += runeCount(p.Text) + runeCount(p.Notes) + cellRunes(p.Header)
		for _, r := range p.Rows {
			n += cellRunes(r)
		}
	}
	return n
}

func cellRunes(cells []string) int {
	n := 0
	for _, c := range cells {
		n += runeCount(c)
	}
	return n
}

// settle decides what a reader's error means for the document: nothing
// when the budget stopped it; a partly read document (Truncated) when some
// text came out before the failure; otherwise the failure, as ErrTooLarge
// when a bound stopped it and ErrCorrupt for anything else.
func settle(err error, b *builder) error {
	switch {
	case err == nil || errors.Is(err, errFull):
		return nil
	case errors.Is(err, ErrEncrypted) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrNoText):
		return err
	case len(b.parts) > 0:
		b.truncated = true
		return nil
	case errors.Is(err, ErrTooLarge):
		return ErrTooLarge
	}
	return corrupt(err)
}

// cutRunes keeps the first n runes of s.
func cutRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// lineBreaks normalizes every line ending to "\n".
var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n\n", "\f", "\n\n", "\v", "\n")

// clean makes extracted text storable and readable: invalid bytes,
// controls, zero-width characters, soft hyphens, replacement and
// private-use characters are dropped, and each line is trimmed. Prose
// (keepIndent false) collapses every run of spaces to one; plain text keeps
// its indentation (YAML, JSON, code). At most one blank line separates
// paragraphs, and the result has no leading or trailing blank line.
func clean(s string, keepIndent bool) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = lineBreaks.Replace(s)
	var out strings.Builder
	out.Grow(len(s))
	blank, started := 0, false
	for len(s) > 0 {
		line := s
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			line, s = s[:i], s[i+1:]
		} else {
			s = ""
		}
		line = cleanLine(line, keepIndent)
		if line == "" {
			blank++
			continue
		}
		if started {
			if blank > 0 {
				out.WriteString("\n\n")
			} else {
				out.WriteByte('\n')
			}
		}
		out.WriteString(line)
		started, blank = true, 0
	}
	return out.String()
}

// cleanLine cleans one line (no "\n" inside).
func cleanLine(line string, keepIndent bool) string {
	if simpleLine(line, keepIndent) {
		return strings.TrimRight(line, " \t")
	}
	var b strings.Builder
	b.Grow(len(line))
	space := false
	for _, r := range line {
		if dropRune(r) {
			continue
		}
		if keepIndent {
			switch {
			case r == '\t':
				b.WriteByte('\t')
			case unicode.IsSpace(r):
				b.WriteByte(' ')
			default:
				b.WriteRune(r)
			}
			continue
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return strings.TrimRight(b.String(), " \t")
}

// simpleLine reports whether a line needs no work beyond trimming its end:
// printable ASCII, no leading space, and (for prose) no double space or tab.
func simpleLine(line string, keepIndent bool) bool {
	prevSpace := true
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c >= 0x80 || c < 0x20 && c != '\t' || c == 0x7f:
			return false
		case c == '\t':
			if !keepIndent {
				return false
			}
		case c == ' ':
			if prevSpace && !keepIndent {
				return false
			}
			prevSpace = true
			continue
		}
		prevSpace = false
	}
	return true
}

// dropRune reports characters that never belong in extracted text.
func dropRune(r rune) bool {
	switch {
	case r == '\t' || r == ' ':
		return false
	case r < 0x20, r >= 0x7f && r < 0xa0:
		return true
	case r == 0xad, r == 0x200b, r == 0x200c, r == 0x200d, r == 0x2060, r == 0xfeff, r == utf8.RuneError, r == 0xfffe, r == 0xffff:
		return true
	case r >= 0xe000 && r <= 0xf8ff:
		return true
	}
	return false
}

// oneLine cleans a text that must stay on one line (a heading, a cell).
func oneLine(s string) string {
	return strings.Join(strings.Fields(clean(s, false)), " ")
}

// cell cleans a table cell and bounds it to max runes ("…" when cut).
func cell(s string, maxRunes int) string {
	s = oneLine(s)
	if runeCount(s) > maxRunes {
		s = strings.TrimSpace(cutRunes(s, maxRunes-1)) + "…"
	}
	return s
}

// paragraphs splits cleaned text on blank lines. A paragraph keeps the
// indentation of its first line (plain text, code).
func paragraphs(s string) []string {
	var out []string
	for p := range strings.SplitSeq(s, "\n\n") {
		if strings.TrimSpace(p) != "" {
			out = append(out, strings.Trim(p, "\n"))
		}
	}
	return out
}
