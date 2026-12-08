package extract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/klippa-app/go-pdfium"
	pdfiumerr "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// PDFium reads the PDFs github.com/ledongthuc/pdf cannot: a cross-reference
// table it cannot follow, a font or a page it panics on, a file it finds
// no text in because it could not decode the text. It is Chrome's PDF
// engine compiled to WebAssembly (go-pdfium) and run by wazero: the
// engine's memory is the module's own, so a bug of the engine stays inside
// it, and it runs in an extraction child like every parser (pdfiumKind),
// under the same limits and seccomp filter.
//
// Compiling the module takes seconds, too long for one child per file: a
// child loads it compiled from a cache directory (about 0.1 s), before its
// seccomp filter, which forbids opening files, is installed. The runner
// fills the cache when it starts (Runner.WarmPDFium); a child that finds
// it empty compiles the module and fills it itself.

// pdfiumKind is the kind a runner sends a PDF to PDFium with, after the
// library failed on it; never a file's kind.
const pdfiumKind = "pdf-pdfium"

// errPDFiumUnavailable: the child could not load PDFium (no cache
// directory, a module that does not compile). Not the file's problem: the
// runner keeps what the library said.
var errPDFiumUnavailable = errors.New("extract: pdfium is not available")

// pdfiumPageCharsMax is the number of characters above which a page is
// left out (a dense page of text holds 3,000 to 6,000): each character
// costs a few calls into the module.
const pdfiumPageCharsMax = 200_000

// pdfiumEngine is PDFium loaded in a child.
type pdfiumEngine struct {
	pool pdfium.Pool
	inst pdfium.Pdfium
}

// openPDFium loads the module compiled from cacheDir (compiling it there
// when it is not yet) and starts its one instance. The child calls it
// before its seccomp filter. The module reaches no file (no directory is
// mounted) and prints nowhere: the child's output is its answer.
func openPDFium(cacheDir string) (*pdfiumEngine, error) {
	if cacheDir == "" {
		return nil, errPDFiumUnavailable
	}
	cache, err := wazero.NewCompilationCacheWithDir(cacheDir)
	if err != nil {
		return nil, err
	}
	pool, err := webassembly.Init(webassembly.Config{
		MinIdle:  1,
		MaxIdle:  1,
		MaxTotal: 1,
		FSConfig: wazero.NewFSConfig(),
		// The module lowers setjmp/longjmp to exception handling.
		RuntimeConfig: wazero.NewRuntimeConfig().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
			WithCompilationCache(cache),
		Stdout: io.Discard,
		Stderr: io.Discard,
	})
	if err != nil {
		return nil, err
	}
	inst, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		_ = pool.Close()
		return nil, err
	}
	return &pdfiumEngine{pool: pool, inst: inst}, nil
}

// parsePDFium reads data with PDFium under the rules of parsePDF (readPDF):
// the same bounds, and a scan, a file too large and an unreadable one told
// apart the same way.
func parsePDFium(e *pdfiumEngine, data []byte, lim Limits) (doc *Doc, err error) {
	lim = lim.orDefault()
	defer func() {
		if r := recover(); r != nil {
			doc, err = nil, panicCause(r)
		}
	}()
	if int64(len(data)) > lim.MaxBytes {
		return nil, ErrTooLarge
	}
	opened, err := e.inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		if errors.Is(err, pdfiumerr.ErrPassword) || errors.Is(err, pdfiumerr.ErrSecurity) {
			return nil, ErrEncrypted
		}
		return nil, corrupt(fmt.Errorf("pdfium: %w", err))
	}
	defer func() {
		_, _ = e.inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: opened.Document})
	}()
	b := newBuilder(lim)
	if err := readPDF(pdfiumPDF{inst: e.inst, doc: opened.Document}, b); err != nil {
		return nil, err
	}
	doc = b.doc()
	if doc.Chars == 0 {
		return nil, ErrNoText
	}
	return doc, nil
}

// pdfiumPDF is a PDF opened by PDFium.
type pdfiumPDF struct {
	inst pdfium.Pdfium
	doc  references.FPDF_DOCUMENT
}

func (p pdfiumPDF) numPages() (int, error) {
	res, err := p.inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: p.doc})
	if err != nil {
		return 0, err
	}
	return res.PageCount, nil
}

// pageText rebuilds a page from its characters as the layout takes them
// (pdfLayout): each one's origin on its baseline, its advance, its
// rendered size. Left out: characters PDFium generated (the spaces and
// line breaks of its own layout: the layout finds those from the
// positions), and text not written horizontally. A hyphen PDFium marks
// as cutting a word at the end of a line stays a hyphen, which the
// layout joins.
func (p pdfiumPDF) pageText(i int) (string, int, int64, error) {
	page, err := p.inst.FPDF_LoadPage(&requests.FPDF_LoadPage{Document: p.doc, Index: i - 1})
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _, _ = p.inst.FPDF_ClosePage(&requests.FPDF_ClosePage{Page: page.Page}) }()
	tp, err := p.inst.FPDFText_LoadPage(&requests.FPDFText_LoadPage{Page: requests.Page{ByReference: &page.Page}})
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _, _ = p.inst.FPDFText_ClosePage(&requests.FPDFText_ClosePage{TextPage: tp.TextPage}) }()
	count, err := p.inst.FPDFText_CountChars(&requests.FPDFText_CountChars{TextPage: tp.TextPage})
	if err != nil {
		return "", 0, 0, err
	}
	n := count.Count
	if n > pdfiumPageCharsMax {
		return "", n, 0, errPDFPageLarge
	}
	gs := make([]glyph, 0, n)
	for k := 0; k < n; k++ {
		if g, ok := p.glyph(tp.TextPage, k); ok {
			gs = append(gs, g)
		}
	}
	return layoutGlyphs(gs), n, 0, nil
}

// glyph is character k of a text page, or false when the layout leaves it
// out.
func (p pdfiumPDF) glyph(tp references.FPDF_TEXTPAGE, k int) (glyph, bool) {
	gen, err := p.inst.FPDFText_IsGenerated(&requests.FPDFText_IsGenerated{TextPage: tp, Index: k})
	if err != nil || gen.IsGenerated {
		return glyph{}, false
	}
	u, err := p.inst.FPDFText_GetUnicode(&requests.FPDFText_GetUnicode{TextPage: tp, Index: k})
	if err != nil || u.Unicode == 0 || u.Unicode > unicodeMax {
		return glyph{}, false
	}
	r := rune(u.Unicode)
	if r == 2 { // PDFium's mark for a hyphen that cuts a word
		r = '-'
	}
	angle, err := p.inst.FPDFText_GetCharAngle(&requests.FPDFText_GetCharAngle{TextPage: tp, Index: k})
	if err != nil || !horizontal(float64(angle.CharAngle)) {
		return glyph{}, false
	}
	origin, err := p.inst.FPDFText_GetCharOrigin(&requests.FPDFText_GetCharOrigin{TextPage: tp, Index: k})
	if err != nil {
		return glyph{}, false
	}
	box, err := p.inst.FPDFText_GetLooseCharBox(&requests.FPDFText_GetLooseCharBox{TextPage: tp, Index: k})
	if err != nil {
		return glyph{}, false
	}
	size, err := p.inst.FPDFText_GetFontSize(&requests.FPDFText_GetFontSize{TextPage: tp, Index: k})
	if err != nil {
		return glyph{}, false
	}
	scale := 1.0
	if m, err := p.inst.FPDFText_GetMatrix(&requests.FPDFText_GetMatrix{TextPage: tp, Index: k}); err == nil {
		if s := math.Hypot(float64(m.Matrix.C), float64(m.Matrix.D)); s > 0 {
			scale = s
		}
	}
	w := math.Abs(float64(box.Rect.Right - box.Rect.Left))
	return pdfGlyph(origin.X, origin.Y, w, size.FontSize*scale, string(r))
}

// unicodeMax is the largest code point.
const unicodeMax = 0x10FFFF

// horizontal reports an angle (radians, counterclockwise) of text written
// left to right, give or take a few degrees.
func horizontal(a float64) bool {
	a = math.Mod(a, 2*math.Pi)
	if a < 0 {
		a += 2 * math.Pi
	}
	return a < 0.1 || a > 2*math.Pi-0.1
}

// warmPDF is a one-page PDF of one line of text, for WarmPDFium.
func warmPDF() []byte {
	return pdfOfLines([]pdfTextLine{{X: 72, Y: 720, Size: 12, Text: "Exorails reads this page to prepare its PDF reader."}})
}

// pdfTextLine is one line of text drawn in Helvetica (WinAnsi: accents are
// written as their Latin-1 byte).
type pdfTextLine struct {
	X, Y, Size float64
	Text       string
}

// pdfOfLines is a one-page PDF of lines of text: the warm-up document, and
// the tests' documents.
func pdfOfLines(lines []pdfTextLine) []byte {
	var content bytes.Buffer
	for _, l := range lines {
		fmt.Fprintf(&content, "BT /F1 %g Tf %g %g Td (%s) Tj ET\n", l.Size, l.X, l.Y, pdfLatin1(l.Text))
	}
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", content.Len(), content.String()),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// pdfLatin1 escapes s for a PDF literal string in WinAnsi.
func pdfLatin1(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x80:
			b.WriteRune(r)
		case r <= 0xFF:
			fmt.Fprintf(&b, "\\%03o", r)
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}
