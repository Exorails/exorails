package extract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// PDF: the text layer of each page, rebuilt into lines and paragraphs from
// the positions of its glyphs. A PDF without a text layer (a scan) is
// ErrNoText; one that needs a password, or whose encryption the library
// cannot read, is ErrEncrypted.

// pdfMinChars is the average number of characters per page below which a
// PDF is taken for a scan.
const pdfMinChars = 30

// The library turns every glyph of a page into a Text of about 300 bytes
// before anything else applies, and its content streams are compressed: a
// few KB of Flate can hold millions of glyphs. So the decoded content of a
// page is measured before it is interpreted:
//   - a page whose content passes pdfPageContentMax (a dense page of text
//     is 5 to 100 KB) is left out, and the document is partly read;
//   - so is a page whose content is split into more than
//     pdfPageStreamsMax streams (the library opens them all at once);
//   - reading stops once the pages read hold pdfDocContentMax of content,
//     or the text passes Limits.MaxChars: the rest would be cut anyway;
//   - and once the library interpreted pdfGlyphsPerChar glyphs for each
//     character the text may hold (about 0.6 µs a glyph: 4 million, about
//     2.5 s): glyphs the layout leaves out (a tiny size, text on its side)
//     count no character, so pages of them, each under the page limit,
//     kept a reader busy for tens of seconds and returned no text.
//
// A PDF all of whose pages were left out, or read to the glyph budget
// without a character, is ErrTooLarge. The child's hard memory limit
// stays the last word on anything else (fonts, images).
const (
	pdfPageContentMax = 512 << 10
	pdfPageStreamsMax = 256
	pdfDocContentMax  = 64 << 20
	pdfGlyphsPerChar  = 4
)

func parsePDF(data []byte, b *builder) error {
	r, err := pdf.NewReaderEncrypted(pdfHeaderFix{bytes.NewReader(data)}, int64(len(data)), func() string { return "" })
	if err != nil || r == nil {
		if bytes.Contains(data, []byte("/Encrypt")) {
			return ErrEncrypted
		}
		return ErrCorrupt
	}
	w := &widthCount{}
	if err := readPDF(libraryPDF{r, w}, b); err != nil {
		return err
	}
	// Most glyphs without a width: the fonts are CID fonts, whose widths
	// the library does not read, so a line's glyphs share one position and
	// only the file's order places them. PDFium measures them (Doc.Approx).
	b.approx = w.all > 0 && 2*w.zero > w.all
	return nil
}

// widthCount counts the glyphs the library read, and those it found no
// width for.
type widthCount struct{ zero, all int }

// pdfSource is a PDF opened by one of the readers (this library, PDFium):
// its page count, and the text of one page (1-based) with the number of
// glyphs interpreted for it and the decoded content it cost against
// pdfDocContentMax. A page left out as too large is errPDFPageLarge;
// another error is a page the reader could not read.
type pdfSource interface {
	numPages() (int, error)
	pageText(i int) (text string, glyphs int, content int64, err error)
}

var errPDFPageLarge = errors.New("extract: pdf page too large")

// readPDF reads the pages of src into b, within the bounds above, and
// tells a scan (ErrNoText), a file too large to read (ErrTooLarge) and one
// no page of which could be read (ErrCorrupt) apart.
func readPDF(src pdfSource, b *builder) error {
	n, err := src.numPages()
	if err != nil {
		return ErrCorrupt
	}
	if n <= 0 {
		return ErrNoText
	}
	if n > b.lim.MaxPages {
		n = b.lim.MaxPages
		b.truncated = true
	}
	var texts []string
	chars, runes, read, large, glyphs := 0, 0, 0, 0, 0
	budget := false // stopped at the glyph budget
	var content int64
	for i := 1; i <= n; i++ {
		if runes >= b.lim.MaxChars || content >= pdfDocContentMax {
			b.truncated = true
			break
		}
		if glyphs >= pdfGlyphsPerChar*b.lim.MaxChars {
			b.truncated, budget = true, true
			break
		}
		text, interpreted, size, err := src.pageText(i)
		glyphs += interpreted
		content += size
		if errors.Is(err, errPDFPageLarge) {
			large++
			b.truncated = true
			texts = append(texts, "")
			continue
		}
		if err == nil {
			read++
		}
		text = clean(text, false)
		for _, c := range text {
			if !unicode.IsSpace(c) {
				chars++
			}
		}
		runes += runeCount(text)
		texts = append(texts, text)
	}
	switch {
	case (large > 0 || budget) && chars == 0:
		return ErrTooLarge
	case read == 0:
		return &corruptError{cause: "no page could be read"}
	case chars < pdfMinChars*read: // pages that could not be read are not scans
		return ErrNoText
	}
	for i, text := range texts {
		if err := b.page(text, fmt.Sprintf("p. %d", i+1)); err != nil {
			return settle(err, b)
		}
	}
	return nil
}

// libraryPDF is a PDF read by github.com/ledongthuc/pdf.
type libraryPDF struct {
	r *pdf.Reader
	w *widthCount
}

func (l libraryPDF) numPages() (int, error) { return pdfPages(l.r) }

// pageText measures the page's decoded content before interpreting it:
// the library turns every glyph into a Text first.
func (l libraryPDF) pageText(i int) (string, int, int64, error) {
	size, err := pdfContentSize(l.r, i, pdfPageContentMax)
	if err != nil {
		return "", 0, 0, err
	}
	if size > pdfPageContentMax {
		return "", 0, 0, errPDFPageLarge
	}
	text, glyphs, err := pdfPageText(l.r, i, l.w)
	return text, glyphs, size, err
}

// pdfHeaderFix lets the library open a PDF 2.0 file: it only accepts
// "%PDF-1.x", and 2.0 changes nothing it reads.
type pdfHeaderFix struct{ r io.ReaderAt }

func (h pdfHeaderFix) ReadAt(p []byte, off int64) (int, error) {
	n, err := h.r.ReadAt(p, off)
	if off < 8 && n > 0 {
		var head [8]byte
		if k, _ := h.r.ReadAt(head[:], 0); k == 8 && string(head[:]) == "%PDF-2.0" {
			fixed := []byte("%PDF-1.7")
			for i := int(off); i < 8 && i-int(off) < n; i++ {
				p[i-int(off)] = fixed[i]
			}
		}
	}
	return n, err
}

// pdfPages is the page count; the library panics on a broken page tree.
func pdfPages(r *pdf.Reader) (n int, err error) {
	defer func() {
		if x := recover(); x != nil {
			n, err = 0, ErrCorrupt
		}
	}()
	return r.NumPage(), nil
}

// pdfContentSize is the decoded size of a page's content, read up to
// max+1 bytes one stream at a time (a stream that inflates to gigabytes
// costs max bytes), or max+1 for a page of more than pdfPageStreamsMax
// streams. A page the library cannot read is an error.
func pdfContentSize(r *pdf.Reader, i int, max int64) (n int64, err error) {
	defer func() {
		if x := recover(); x != nil {
			n, err = 0, ErrCorrupt
		}
	}()
	p := r.Page(i)
	if p.V.IsNull() {
		return 0, nil
	}
	c := p.V.Key("Contents")
	var streams []pdf.Value
	switch c.Kind() {
	case pdf.Stream:
		streams = []pdf.Value{c}
	case pdf.Array:
		if c.Len() > pdfPageStreamsMax {
			return max + 1, nil
		}
		for k := 0; k < c.Len(); k++ {
			streams = append(streams, c.Index(k))
		}
	}
	for _, s := range streams {
		if s.Kind() != pdf.Stream {
			continue
		}
		rd := s.Reader()
		m, err := io.Copy(io.Discard, io.LimitReader(rd, max+1-n))
		_ = rd.Close()
		n += m
		if n > max {
			return n, nil
		}
		if err != nil {
			return n, ErrCorrupt
		}
	}
	return n, nil
}

// pdfPageText rebuilds the text of one page, and says how many glyphs the
// library interpreted for it; a page the library cannot read (it panics
// on malformed content) is an error, not a crash.
func pdfPageText(r *pdf.Reader, i int, w *widthCount) (text string, glyphs int, err error) {
	defer func() {
		if x := recover(); x != nil {
			text, err = "", ErrCorrupt
		}
	}()
	p := r.Page(i)
	if p.V.IsNull() {
		return "", 0, nil
	}
	c := p.Content().Text
	if w != nil {
		for _, t := range c {
			if strings.TrimSpace(t.S) != "" {
				w.all++
				if t.W == 0 {
					w.zero++
				}
			}
		}
	}
	return pdfLayout(c), len(c), nil
}

// glyph is one drawn character.
type glyph struct {
	x, y, w, size float64
	s             string
}

// pdfLine is a run of glyphs on one baseline.
type pdfLine struct {
	y, size float64
	glyphs  []glyph
}

// pdfLayout rebuilds lines and paragraphs from glyph positions:
//   - text turned on its side is left out;
//   - glyphs are sorted top to bottom, then left to right, and a glyph more
//     than half its size above or below the line's baseline starts a new
//     line (so superscripts and slightly shifted runs stay on their line);
//   - a gap wider than a fifth of the size between two glyphs is a space;
//   - a vertical step larger than 1.6 × the font size, or a change of font
//     size, starts a new paragraph;
//   - a hyphen ending a line joins the next line when it starts lowercase.
func pdfLayout(texts []pdf.Text) string {
	gs := make([]glyph, 0, len(texts))
	for _, t := range texts {
		// The size is the text matrix's horizontal scale: next to nothing
		// for text turned on its side (a margin note), whose glyphs, one
		// per line, would read as noise.
		if g, ok := pdfGlyph(t.X, t.Y, t.W, math.Abs(t.FontSize), t.S); ok {
			gs = append(gs, g)
		}
	}
	return layoutGlyphs(gs)
}

// pdfGlyph is one drawn character as the layout takes it, or false for one
// it leaves out: no text, a control or invisible character, or a size of
// next to nothing (text on its side).
func pdfGlyph(x, y, w, size float64, s string) (glyph, bool) {
	r, _ := utf8.DecodeRuneInString(s)
	if s == "" || r == utf8.RuneError || unicode.IsControl(r) || dropRune(r) || size < 0.5 {
		return glyph{}, false
	}
	return glyph{x: x, y: y, w: w, size: size, s: s}, true
}

// layoutGlyphs is pdfLayout on glyphs of either reader (this library's
// Text, PDFium's characters).
func layoutGlyphs(gs []glyph) string {
	if len(gs) == 0 {
		return ""
	}
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].y > gs[j].y })
	var lines []*pdfLine
	for _, g := range gs {
		if n := len(lines); n > 0 && math.Abs(g.y-lines[n-1].y) <= 0.5*math.Max(g.size, lines[n-1].size) {
			l := lines[n-1]
			l.glyphs = append(l.glyphs, g)
			l.size = math.Max(l.size, g.size)
			continue
		}
		lines = append(lines, &pdfLine{y: g.y, size: g.size, glyphs: []glyph{g}})
	}
	var out []byte
	var prev *pdfLine
	for _, l := range lines {
		text := l.text()
		if text == "" {
			continue
		}
		if prev != nil {
			step := prev.y - l.y
			small := math.Min(prev.size, l.size)
			switch {
			case step > 1.6*small || l.size > 1.25*prev.size || prev.size > 1.25*l.size:
				out = append(out, "\n\n"...)
			case len(out) > 1 && out[len(out)-1] == '-' && out[len(out)-2] != ' ' && startsLower(text):
				out = out[:len(out)-1] // a word cut at the end of the line
			default:
				out = append(out, '\n')
			}
		}
		out = append(out, text...)
		prev = l
	}
	return string(out)
}

// text renders one line: glyphs left to right (stable, so glyphs drawn at
// one position keep their order), a space where the gap is wide, and a
// glyph drawn twice at the same place (fake bold) once. A line most of
// whose glyphs have no width (a CID font the library cannot measure)
// keeps the file's order: its positions move by kerning alone, and sorting
// them would shuffle the letters.
func (l *pdfLine) text() string {
	zero := 0
	for _, g := range l.glyphs {
		if g.w == 0 && !isSpaceGlyph(g.s) {
			zero++
		}
	}
	if 2*zero <= len(l.glyphs) {
		sort.SliceStable(l.glyphs, func(i, j int) bool { return l.glyphs[i].x < l.glyphs[j].x })
	}
	var b strings.Builder
	var last *glyph
	for i := range l.glyphs {
		g := &l.glyphs[i]
		if last != nil {
			if g.s == last.s && math.Abs(g.x-last.x) < 0.1*g.size && g.w > 0 {
				continue
			}
			gap := g.x - (last.x + last.w)
			if gap > 0.2*g.size && !isSpaceGlyph(last.s) && !isSpaceGlyph(g.s) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(g.s)
		last = g
	}
	return strings.TrimSpace(b.String())
}

func startsLower(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLower(r)
}

func isSpaceGlyph(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r)
}
