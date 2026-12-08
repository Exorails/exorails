package extract

import (
	"bytes"
	"encoding/csv"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// DecodeText turns the bytes of a text file into a string: UTF-8 (a BOM is
// dropped), UTF-16 with a BOM or recognizably without one, else
// Windows-1252. It only decodes: line endings and spacing are left as they
// are, so valid UTF-8 comes back byte for byte. Bytes that are not text (a
// NUL outside UTF-16, or mostly control characters) are ErrUnsupported.
func DecodeText(b []byte) (string, error) {
	switch {
	case bytes.HasPrefix(b, []byte{0xef, 0xbb, 0xbf}):
		b = b[3:]
		if isBinary(b) {
			return "", ErrUnsupported
		}
		return strings.ToValidUTF8(string(b), "\ufffd"), nil
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}):
		return decodeUTF16(b, unicode.LittleEndian)
	case bytes.HasPrefix(b, []byte{0xfe, 0xff}):
		return decodeUTF16(b, unicode.BigEndian)
	}
	if e, ok := sniffUTF16(b); ok {
		return decodeUTF16(b, e)
	}
	if isBinary(b) {
		return "", ErrUnsupported
	}
	if utf8.Valid(b) {
		return string(b), nil
	}
	s, err := charmap.Windows1252.NewDecoder().Bytes(b)
	if err != nil {
		return "", ErrUnsupported
	}
	return string(s), nil
}

func decodeUTF16(b []byte, e unicode.Endianness) (string, error) {
	s, err := unicode.UTF16(e, unicode.UseBOM).NewDecoder().Bytes(b)
	if err != nil {
		return "", ErrUnsupported
	}
	if isBinary(s) {
		return "", ErrUnsupported
	}
	return string(s), nil
}

// sniffUTF16 recognizes UTF-16 without a BOM by its zero bytes: mostly
// Latin text has a zero in every other byte.
func sniffUTF16(b []byte) (unicode.Endianness, bool) {
	n := min(len(b), 4096) &^ 1
	if n < 4 {
		return unicode.LittleEndian, false
	}
	var even, odd int
	for i := 0; i < n; i += 2 {
		if b[i] == 0 {
			even++
		}
		if b[i+1] == 0 {
			odd++
		}
	}
	pairs := n / 2
	switch {
	case odd*10 >= pairs*4 && even*20 < pairs:
		return unicode.LittleEndian, true
	case even*10 >= pairs*4 && odd*20 < pairs:
		return unicode.BigEndian, true
	}
	return unicode.LittleEndian, false
}

// isBinary reports bytes that are not text: a NUL, or more than one control
// character in ten among the first 8 KiB.
func isBinary(b []byte) bool {
	if bytes.IndexByte(b, 0) >= 0 {
		return true
	}
	head := b[:min(len(b), 8192)]
	ctl := 0
	for _, c := range head {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != '\v' && c != 0x1b {
			ctl++
		}
	}
	return len(head) > 0 && ctl*10 > len(head)
}

// parseText reads plain text (txt, json, xml, yaml): paragraphs split on
// blank lines, indentation kept.
func parseText(data []byte, b *builder) error {
	s, err := DecodeText(data)
	if err != nil {
		return err
	}
	for _, p := range paragraphs(clean(s, true)) {
		if err := b.text(Para, 0, p); err != nil {
			return settle(err, b)
		}
	}
	return nil
}

// parseHTML reads an HTML page as paragraphs of its text.
func parseHTML(data []byte, b *builder) error {
	s, err := DecodeText(data)
	if err != nil {
		return err
	}
	for _, p := range paragraphs(clean(HTMLToText(s), false)) {
		if err := b.text(Para, 0, p); err != nil {
			return settle(err, b)
		}
	}
	return nil
}

// parseCSV reads comma- or semicolon-separated values (the separator is
// the one the first line uses most: French spreadsheets write ';'). Its
// records are bounded first (boundRecords).
func parseCSV(data []byte, b *builder) error {
	s, err := DecodeText(data)
	if err != nil {
		return err
	}
	s = strings.TrimPrefix(s, "\ufeff")
	comma := sniffComma(s)
	s, cut := boundRecords(s, byte(comma), csvRecordMax(b.lim))
	r := csv.NewReader(strings.NewReader(s))
	r.Comma = comma
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	acc := newSheet(b, "", false)
	acc.truncated = cut
	for n := 1; ; n++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// A malformed record: the rest is not trusted.
			acc.truncated = true
			break
		}
		if !acc.row(n, rec, false) {
			break
		}
	}
	return settle(acc.flush(), b)
}

// parseTSV reads tab-separated values: one record per line, no quoting.
// A line is split into at most MaxCols cells and the rest of it, which is
// never kept: one line of 25 MiB costs no more than its text.
func parseTSV(data []byte, b *builder) error {
	s, err := DecodeText(data)
	if err != nil {
		return err
	}
	s = lineBreaks.Replace(strings.TrimPrefix(s, "\ufeff"))
	acc := newSheet(b, "", false)
	n := 0
	for line := range strings.SplitSeq(strings.TrimRight(s, "\n"), "\n") {
		n++
		if !acc.row(n, strings.SplitN(line, "\t", b.lim.MaxCols+1), false) {
			break
		}
	}
	return settle(acc.flush(), b)
}

// csvRecordMax bounds a record of a delimited file before encoding/csv
// reads it: the reader holds a whole record in memory, every field a
// string, so one line of 25 MiB cost it 40 times its size. Nothing past
// the bound would be kept (MaxCols cells of MaxCell runes take far less);
// it is at least 1 MiB, so one long cell does not take the cells after it.
func csvRecordMax(lim Limits) int { return max(lim.MaxCols*(lim.MaxCell*4+3), 1<<20) }

// boundRecords cuts every record of s longer than limit bytes: its first
// limit bytes are kept (on a character boundary, a quoted field closed)
// and the rest of it is dropped. cut reports whether a record was cut; s
// comes back as it is when none was. Records end as encoding/csv with
// LazyQuotes reads them (csvState).
func boundRecords(s string, comma byte, limit int) (string, bool) {
	var out strings.Builder
	cut := false
	flush := func(from, to int) {
		rec := s[from:to]
		if len(rec) <= limit {
			if cut {
				out.WriteString(rec)
			}
		} else {
			if !cut {
				cut = true
				out.Grow(len(s))
				out.WriteString(s[:from])
			}
			n := limit
			for n > 0 && !utf8.RuneStart(rec[n]) {
				n--
			}
			rec = rec[:n]
			out.WriteString(rec)
			st := csvState{comma: comma, fieldStart: true}
			for i := 0; i < len(rec); {
				k, _ := st.step(rec, i)
				i += k
			}
			if st.quoted {
				out.WriteByte('"')
			}
		}
		if cut && to < len(s) {
			out.WriteByte('\n')
		}
	}
	st := csvState{comma: comma, fieldStart: true}
	from := 0
	for i := 0; i < len(s); {
		k, end := st.step(s, i)
		if end {
			flush(from, i)
			from = i + 1
		}
		i += k
	}
	if from < len(s) {
		flush(from, len(s))
	}
	if !cut {
		return s, false
	}
	return out.String(), true
}

// csvState follows a delimited file the way encoding/csv reads it with
// LazyQuotes: a field is quoted only when it starts with a quote; inside
// it, "" is a quote, and a quote followed by the separator, a line break
// or the end closes it (any other quote is kept as it is); a line break
// outside quotes ends the record.
type csvState struct {
	comma      byte
	fieldStart bool
	quoted     bool
}

// step reads the byte at i and reports how many bytes it took and whether
// it ended a record.
func (st *csvState) step(s string, i int) (n int, end bool) {
	c := s[i]
	if st.quoted {
		if c == '"' {
			switch rest := s[i+1:]; {
			case strings.HasPrefix(rest, `"`):
				return 2, false
			case rest == "", rest[0] == st.comma, rest[0] == '\n', strings.HasPrefix(rest, "\r\n"), rest == "\r":
				st.quoted = false
			}
		}
		return 1, false
	}
	switch c {
	case '"':
		st.quoted = st.fieldStart
		st.fieldStart = false
	case st.comma:
		st.fieldStart = true
	case '\n':
		st.fieldStart = true
		return 1, true
	default:
		st.fieldStart = false
	}
	return 1, false
}

// sniffComma picks ',' or ';' from the first line, outside quotes.
func sniffComma(s string) rune {
	line := s
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		line = s[:i]
	}
	var commas, semis int
	quoted := false
	for _, r := range line {
		switch r {
		case '"':
			quoted = !quoted
		case ',':
			if !quoted {
				commas++
			}
		case ';':
			if !quoted {
				semis++
			}
		}
	}
	if semis > commas {
		return ';'
	}
	return ','
}

// sheet accumulates the rows of one spreadsheet or delimited file into
// Table parts. Rows keep their spreadsheet numbers: a short run of empty
// rows is kept in place (empty), a longer one starts a new part with the
// same header.
type sheet struct {
	b         *builder
	name      string
	typed     bool // cells carry their type (xlsx): the header is a row of strings
	header    []string
	headerRow int
	seen      bool // the first non-empty row was looked at
	rows      [][]string
	start     int // row number of rows[0]
	last      int // row number of the last row kept
	count     int // rows kept for this sheet (Limits.MaxRows)
	emitted   bool
	truncated bool
	done      bool
}

// maxGap is the longest run of empty rows kept inside one part.
const maxGap = 10

func newSheet(b *builder, name string, typed bool) *sheet {
	return &sheet{b: b, name: name, typed: typed}
}

// row adds spreadsheet row n (1-based, increasing). strs says whether every
// non-empty cell of a typed row is a string. It returns false when no more
// rows are wanted.
func (s *sheet) row(n int, raw []string, strs bool) bool {
	if s.done {
		return false
	}
	lim := s.b.lim
	cells := make([]string, 0, min(len(raw), lim.MaxCols))
	for i, c := range raw {
		if i >= lim.MaxCols {
			if strings.TrimSpace(c) != "" {
				s.truncated = true
			}
			continue
		}
		cells = append(cells, cell(c, lim.MaxCell))
	}
	for len(cells) > 0 && cells[len(cells)-1] == "" {
		cells = cells[:len(cells)-1]
	}
	if len(cells) == 0 {
		return true
	}
	if !s.seen {
		s.seen = true
		if (s.typed && strs) || (!s.typed && looksLikeHeader(cells)) {
			s.header, s.headerRow = cells, n
			return true
		}
	}
	if len(s.rows) > 0 && n-s.last-1 > maxGap {
		if err := s.emit(); err != nil {
			s.done = true
			return false
		}
	}
	if len(s.rows) == 0 {
		s.start = n
	} else {
		for k := s.last + 1; k < n && s.count < lim.MaxRows; k++ {
			s.rows = append(s.rows, nil)
			s.count++
		}
	}
	if s.count >= lim.MaxRows {
		s.truncated, s.done = true, true
		return false
	}
	s.rows = append(s.rows, cells)
	s.last = n
	s.count++
	return true
}

// looksLikeHeader: the first row of a delimited file is its header when no
// cell of it is a number.
func looksLikeHeader(cells []string) bool {
	for _, c := range cells {
		if c == "" {
			continue
		}
		if _, err := strconv.ParseFloat(strings.ReplaceAll(strings.ReplaceAll(c, " ", ""), ",", "."), 64); err == nil {
			return false
		}
	}
	return true
}

// emit writes the pending rows as a Table part.
func (s *sheet) emit() error {
	if len(s.rows) == 0 {
		return nil
	}
	t := Part{Locator: s.name, Header: s.header, Rows: s.rows, RowStart: s.start}
	s.rows, s.emitted = nil, true
	return s.b.table(t)
}

// flush ends the sheet: the pending rows, or the header alone when the
// sheet has nothing else.
func (s *sheet) flush() error {
	if s.truncated {
		s.b.truncated = true
	}
	if err := s.emit(); err != nil {
		return err
	}
	if !s.emitted && len(s.header) > 0 {
		s.emitted = true
		return s.b.table(Part{Locator: s.name, Header: s.header, RowStart: s.headerRow})
	}
	return nil
}
