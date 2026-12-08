package extract

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

// A minimal PDF writer: Helvetica in WinAnsiEncoding with a width table,
// one content stream per page, a classic xref table.

type pdfRun struct {
	x, y, size float64
	text       string
}

type pdfDoc struct {
	pages   [][]pdfRun
	raw     []string // raw content streams, instead of pages
	encrypt string   // an Encrypt dictionary; the trailer gets an ID
	version string   // "1.4" by default
	deflate bool     // content streams FlateDecode-compressed
	repeat  int      // each page lists its content stream this many times
}

func pdfString(t testing.TB, s string) string {
	b, err := charmap.Windows1252.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	out.WriteByte('(')
	for _, c := range b {
		switch {
		case c == '(' || c == ')' || c == '\\':
			out.WriteByte('\\')
			out.WriteByte(c)
		case c >= 0x80 || c < 0x20:
			fmt.Fprintf(&out, "\\%03o", c)
		default:
			out.WriteByte(c)
		}
	}
	out.WriteByte(')')
	return out.String()
}

func (d pdfDoc) bytes(t testing.TB) []byte {
	streams := d.raw
	for _, runs := range d.pages {
		var c strings.Builder
		for _, r := range runs {
			fmt.Fprintf(&c, "BT /F1 %g Tf 1 0 0 1 %g %g Tm %s Tj ET\n", r.size, r.x, r.y, pdfString(t, r.text))
		}
		streams = append(streams, c.String())
	}
	widths := strings.TrimSpace(strings.Repeat("500 ", 224))
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"", // pages, below
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding /FirstChar 32 /LastChar 255 /Widths [" + widths + "] >>",
	}
	var kids []string
	for _, s := range streams {
		page := len(objs) + 1
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
		stream := fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s)+1, s)
		if d.deflate {
			var z bytes.Buffer
			w, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
			_, _ = w.Write([]byte(s))
			_ = w.Close()
			stream = fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", z.Len(), z.String())
		}
		contents := fmt.Sprintf("%d 0 R", page+1)
		if d.repeat > 0 {
			contents = "[" + strings.TrimSpace(strings.Repeat(contents+" ", d.repeat)) + "]"
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %s >>", contents),
			stream)
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(streams))
	trailerExtra := ""
	if d.encrypt != "" {
		objs = append(objs, d.encrypt)
		trailerExtra = fmt.Sprintf(" /Encrypt %d 0 R /ID [<0123456789abcdef0123456789abcdef> <0123456789abcdef0123456789abcdef>]", len(objs))
	}
	version := d.version
	if version == "" {
		version = "1.4"
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-" + version + "\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R%s >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, trailerExtra, xref)
	return buf.Bytes()
}

// line lays out one line of text, word by word, the way a PDF writer that
// positions every word does (no space glyphs): the gaps make the spaces.
func line(x, y, size float64, text string) []pdfRun {
	var runs []pdfRun
	for _, w := range strings.Fields(text) {
		runs = append(runs, pdfRun{x, y, size, w})
		x += float64(len([]rune(w)))*size*0.5 + size*0.3
	}
	return runs
}

func TestPDF(t *testing.T) {
	var p1, p2 []pdfRun
	p1 = append(p1, line(72, 740, 18, "Politique de télétravail")...)
	p1 = append(p1, line(72, 700, 11, "Les salariés peuvent télétravailler deux jours par")...)
	p1 = append(p1, line(72, 686, 11, "semaine, après accord de leur responsable. L'exa-")...)
	p1 = append(p1, line(72, 672, 11, "men de la demande prend une semaine.")...)
	p1 = append(p1, line(72, 640, 11, "Un second paragraphe, plus bas sur la page.")...)
	// Two runs drawn out of order on one line, and a run on a baseline
	// shifted by a point: still one line, in reading order.
	p2 = append(p2, pdfRun{200, 700, 11, "droite"}, pdfRun{72, 700.8, 11, "gauche"})
	p2 = append(p2, line(72, 660, 11, "Préavis : trois mois pour les cadres (article 7).")...)
	pdf := pdfDoc{pages: [][]pdfRun{p1, p2}}.bytes(t)
	d := parts(t, "pdf", pdf, Limits{})
	want := []Part{
		{Kind: Page, Locator: "p. 1", Text: "Politique de télétravail\n\n" +
			"Les salariés peuvent télétravailler deux jours par\nsemaine, après accord de leur responsable. L'examen de la demande prend une semaine.\n\n" +
			"Un second paragraphe, plus bas sur la page."},
		{Kind: Page, Locator: "p. 2", Text: "gauche droite\n\nPréavis : trois mois pour les cadres (article 7)."},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("pdf parts:\n%s", dump(d.Parts))
	}
	// PDF 2.0 opens the same way.
	pdf20 := pdfDoc{pages: [][]pdfRun{p1}, version: "2.0"}.bytes(t)
	if d := parts(t, "pdf", pdf20, Limits{}); !reflect.DeepEqual(d.Parts, want[:1]) {
		t.Fatalf("pdf 2.0: %s", dump(d.Parts))
	}
	// The page cap.
	many := make([][]pdfRun, 5)
	for i := range many {
		many[i] = line(72, 700, 11, fmt.Sprintf("Page numéro %d avec assez de texte pour compter.", i+1))
	}
	d = parts(t, "pdf", pdfDoc{pages: many}.bytes(t), Limits{MaxPages: 3})
	if !d.Truncated || len(d.Parts) != 3 || d.Parts[2].Locator != "p. 3" {
		t.Fatalf("page cap: %s", dump(d.Parts))
	}
}

func TestPDFScanned(t *testing.T) {
	scan := "q 612 0 0 792 0 0 cm /Im1 Do Q"
	if _, err := Parse("pdf", pdfDoc{raw: []string{scan, scan, scan}}.bytes(t), Limits{}); !errors.Is(err, ErrNoText) {
		t.Fatalf("scanned pdf: %v", err)
	}
	// A page number on each page of a scan is not a text layer.
	var pages [][]pdfRun
	for i := range 4 {
		pages = append(pages, []pdfRun{{300, 30, 9, fmt.Sprintf("- %d -", i+1)}})
	}
	if _, err := Parse("pdf", pdfDoc{pages: pages}.bytes(t), Limits{}); !errors.Is(err, ErrNoText) {
		t.Fatalf("scan with page numbers: %v", err)
	}
}

func TestPDFEncrypted(t *testing.T) {
	text := [][]pdfRun{line(72, 700, 11, "Contenu confidentiel du document protégé par un mot de passe.")}
	hex32 := strings.Repeat("ab", 32)
	// RC4 with a user password: the empty password does not open it.
	rc4 := fmt.Sprintf("<< /Filter /Standard /V 2 /R 3 /Length 128 /P -3904 /O <%s> /U <%s> >>", hex32, strings.Repeat("cd", 32))
	if _, err := Parse("pdf", pdfDoc{pages: text, encrypt: rc4}.bytes(t), Limits{}); !errors.Is(err, ErrEncrypted) {
		t.Fatalf("rc4 with a password: %v", err)
	}
	// AES-256, which the library cannot read.
	aes := fmt.Sprintf("<< /Filter /Standard /V 5 /R 6 /Length 256 /P -3904 /O <%s> /U <%s> >>", hex32, hex32)
	if _, err := Parse("pdf", pdfDoc{pages: text, encrypt: aes}.bytes(t), Limits{}); !errors.Is(err, ErrEncrypted) {
		t.Fatalf("aes-256: %v", err)
	}
}

// TestPDFMalformed: broken files give an error, never a panic, whatever
// the damage.
func TestPDFMalformed(t *testing.T) {
	for _, bad := range [][]byte{
		[]byte("%PDF-1.4\ngarbage\n%%EOF\n"),
		[]byte("not a pdf at all"),
		{},
	} {
		if _, err := Parse("pdf", bad, Limits{}); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// Content streams the library panics on (an unbalanced Q, an operator
	// without its operands): the page is lost, not the process.
	good := "BT /F1 11 Tf 1 0 0 1 72 700 Tm (Une page lisible avec assez de texte pour ne pas passer pour un scan.) Tj ET"
	for _, broken := range []string{"Q Q Q", "BT /F1 11 Tf 72 Td (x) Tj ET", "BT /F1 Tf ET"} {
		d, err := Parse("pdf", pdfDoc{raw: []string{good, broken}}.bytes(t), Limits{})
		if err != nil {
			t.Fatalf("%q: %v", broken, err)
		}
		if len(d.Parts) != 1 {
			t.Fatalf("%q: %s", broken, dump(d.Parts))
		}
		if _, err := Parse("pdf", pdfDoc{raw: []string{broken}}.bytes(t), Limits{}); err == nil {
			t.Fatalf("%q alone must fail", broken)
		}
	}
	// Random damage to a valid file.
	valid := pdfDoc{pages: [][]pdfRun{line(72, 700, 11, "Texte de base pour les mutations aléatoires du fichier.")}}.bytes(t)
	rng := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		b := append([]byte(nil), valid...)
		for range 1 + rng.IntN(8) {
			b[rng.IntN(len(b))] = byte(rng.IntN(256))
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic: %v", r)
				}
			}()
			_, _ = Parse("pdf", b, Limits{})
		}()
	}
}

// TestPDFRotated: a margin note turned on its side is left out instead of
// reading one letter per line.
func TestPDFRotated(t *testing.T) {
	body := "BT /F1 11 Tf 1 0 0 1 72 700 Tm (Le texte de la page, assez long pour ne pas passer pour un scan.) Tj ET\n" +
		"BT /F1 9 Tf 0 1 -1 0 20 400 Tm (Texte vertical en marge) Tj ET"
	d := parts(t, "pdf", pdfDoc{raw: []string{body}}.bytes(t), Limits{})
	if got := d.Parts[0].Text; got != "Le texte de la page, assez long pour ne pas passer pour un scan." {
		t.Fatalf("rotated text: %q", got)
	}
}

func TestPDFLayoutSpaces(t *testing.T) {
	// Space glyphs drawn by the writer are kept once; two identical glyphs
	// at one place (fake bold) print once.
	d := parts(t, "pdf", pdfDoc{pages: [][]pdfRun{{
		{72, 700, 11, "Deux mots avec des espaces normaux, et du texte en plus pour la page."},
		{72.3, 700, 11, "Deux mots avec des espaces normaux, et du texte en plus pour la page."},
	}}}.bytes(t), Limits{})
	if got := d.Parts[0].Text; got != "Deux mots avec des espaces normaux, et du texte en plus pour la page." {
		t.Fatalf("spaces: %q", got)
	}
}

// bombStream is a content stream drawing glyphs characters of one string:
// a few KB once compressed.
func bombStream(glyphs int) string {
	return "BT /F1 12 Tf 1 0 0 1 10 10 Tm (" + strings.Repeat("a", glyphs) + ") Tj ET\n"
}

// TestPDFContentBombIsBounded: a page whose compressed content inflates to
// millions of glyphs is left out before the library turns each glyph into
// a Text: the file is too large, or partly read when other pages have
// text, and reading it costs a few MB, in this process or in a child.
func TestPDFContentBombIsBounded(t *testing.T) {
	bomb := pdfDoc{raw: []string{bombStream(8 << 20)}, deflate: true}.bytes(t)
	if len(bomb) > 20<<10 {
		t.Fatalf("the bomb is %d bytes", len(bomb))
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := Parse("pdf", bomb, Limits{})
	runtime.ReadMemStats(&after)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a bomb: %v", err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 128<<20 {
		t.Fatalf("reading the bomb allocated %d MiB", grew>>20)
	}
	start := time.Now()
	if _, err := testRunner(t).Run(context.Background(), "pdf", bomb); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("in a child: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the child took %v", d)
	}

	// Other pages are read; the document says it is partly read.
	var c strings.Builder
	for _, r := range line(72, 700, 11, "Une page de texte ordinaire, lisible.") {
		fmt.Fprintf(&c, "BT /F1 %g Tf 1 0 0 1 %g %g Tm %s Tj ET\n", r.size, r.x, r.y, pdfString(t, r.text))
	}
	mixed := pdfDoc{raw: []string{c.String(), bombStream(8 << 20), c.String()}, deflate: true}.bytes(t)
	d, err := Parse("pdf", mixed, Limits{})
	if err != nil || !d.Truncated || len(d.Parts) != 2 || d.Parts[0].Locator != "p. 1" || d.Parts[1].Locator != "p. 3" ||
		d.Parts[0].Text != "Une page de texte ordinaire, lisible." {
		t.Fatalf("mixed: %+v %v", d, err)
	}

	// A page split into more streams than the library should open at
	// once is left out too.
	if _, err := Parse("pdf", pdfDoc{raw: []string{c.String()}, repeat: pdfPageStreamsMax + 1}.bytes(t), Limits{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too many streams: %v", err)
	}
	if d, err := Parse("pdf", pdfDoc{raw: []string{c.String()}, repeat: 3}.bytes(t), Limits{}); err != nil || d.Truncated {
		t.Fatalf("a page in three streams: %+v %v", d, err)
	}
}

// TestPDFStopsAtTheBudget: pages are read until the text passes MaxChars;
// the rest would be cut anyway, so it is not interpreted (here, pages of
// 400,000 glyphs each, under the page limit).
func TestPDFStopsAtTheBudget(t *testing.T) {
	var streams []string
	for range 5 {
		var c strings.Builder
		for _, r := range line(72, 700, 11, "Chaque page porte une phrase de texte assez longue pour compter.") {
			fmt.Fprintf(&c, "BT /F1 %g Tf 1 0 0 1 %g %g Tm %s Tj ET\n", r.size, r.x, r.y, pdfString(t, r.text))
		}
		streams = append(streams, c.String())
	}
	for range 10 {
		streams = append(streams, bombStream(400_000))
	}
	data := pdfDoc{raw: streams, deflate: true}.bytes(t)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	d, err := Parse("pdf", data, Limits{MaxChars: 200})
	runtime.ReadMemStats(&after)
	if err != nil || !d.Truncated || d.Chars > 200 || len(d.Parts) > 4 {
		t.Fatalf("%+v %v", d, err)
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<20 {
		t.Fatalf("pages past the budget were read: %d MiB allocated", grew>>20)
	}
}

// TestPDFGlyphBudget: pages of glyphs the layout leaves out (a size of
// 0.1), each under the page limit, count no character: 128 of them, a file
// of about 100 KB, kept a reader busy for 40 s and a gateway child to its
// 20 s timeout (R12, ops-3). Reading stops once the library interpreted
// four glyphs for each character the text may hold, within seconds, in
// this process and in a child. A long ordinary PDF is still read whole,
// and text read before the budget is kept.
func TestPDFGlyphBudget(t *testing.T) {
	invisible := "BT /F1 0.1 Tf 1 0 0 1 10 10 Tm (" + strings.Repeat("a", pdfPageContentMax-64) + ") Tj ET\n"
	var pages []string
	for range 128 {
		pages = append(pages, invisible)
	}
	slow := pdfDoc{raw: pages, deflate: true}.bytes(t)
	if len(slow) > 200<<10 {
		t.Fatalf("the file is %d KB", len(slow)>>10)
	}
	limit := 5 * time.Second * slowdown
	start := time.Now()
	if _, err := Parse("pdf", slow, DefaultLimits()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("in process: %v", err)
	}
	if d := time.Since(start); d > limit {
		t.Fatalf("in process: %v", d)
	}
	// In a child, under its data limit: the race detector's shadow memory
	// alone passes that limit, so only a build without it can tell.
	if !race {
		r := testRunner(t)
		r.Timeout = 2 * limit
		start = time.Now()
		if _, err := r.Run(context.Background(), "pdf", slow); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("in a child: %v", err)
		}
		if d := time.Since(start); d > limit {
			t.Fatalf("in a child: %v", d)
		}
	}

	// Text read before the budget is kept: the document is partly read.
	var c strings.Builder
	for l := range 10 {
		for _, r := range line(72, 700-float64(l)*14, 11, "Une ligne de texte ordinaire, lisible, sur la première page.") {
			fmt.Fprintf(&c, "BT /F1 %g Tf 1 0 0 1 %g %g Tm %s Tj ET\n", r.size, r.x, r.y, pdfString(t, r.text))
		}
	}
	d, err := Parse("pdf", pdfDoc{raw: append([]string{c.String()}, pages...), deflate: true}.bytes(t), Limits{MaxChars: 200_000})
	if err != nil || !d.Truncated || len(d.Parts) != 1 || d.Parts[0].Locator != "p. 1" || !strings.HasPrefix(d.Parts[0].Text, "Une ligne de texte ordinaire") {
		t.Fatalf("text, then invisible pages: %+v %v", d, err)
	}

	// 300 pages of text, 10 lines each: read whole.
	var long [][]pdfRun
	for p := range 300 {
		var runs []pdfRun
		for l := range 10 {
			runs = append(runs, line(72, 700-float64(l)*14, 11, fmt.Sprintf("Page %d, ligne %d : le texte ordinaire d'un rapport annuel, sans rien de caché.", p+1, l+1))...)
		}
		long = append(long, runs)
	}
	d, err = Parse("pdf", pdfDoc{pages: long, deflate: true}.bytes(t), DefaultLimits())
	if err != nil || d.Truncated || len(d.Parts) != 300 || !strings.Contains(d.Parts[299].Text, "Page 300, ligne 10") {
		t.Fatalf("300 pages: truncated %v, %d parts, %v", d.Truncated, len(d.Parts), err)
	}
}
