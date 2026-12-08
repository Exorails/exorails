package extract

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// pdfiumRunner is a runner with PDFium, its compiled module cached once for
// the package's tests.
func pdfiumRunner(t *testing.T) *Runner {
	t.Helper()
	if testing.Short() {
		t.Skip("compiles PDFium")
	}
	r := testRunner(t)
	r.Timeout = 60 * time.Second
	r.PDFium = pdfiumTestCache(t)
	return r
}

var pdfiumCacheDir string

func pdfiumTestCache(t *testing.T) string {
	t.Helper()
	if pdfiumCacheDir == "" {
		dir, err := os.MkdirTemp("", "exorails-pdfium-test-")
		if err != nil {
			t.Fatal(err)
		}
		pdfiumCacheDir = dir
	}
	return pdfiumCacheDir
}

// brokenXref is data with its cross-reference table moved where startxref
// no longer points: the library gives up, PDFium rebuilds the table.
func brokenXref(data []byte) []byte {
	i := bytes.LastIndex(data, []byte("startxref\n"))
	return append(append(bytes.Clone(data[:i]), "startxref\n9\n"...), "%%EOF\n"...)
}

// TestPDFiumSecondReading: a PDF the library cannot read is read again by
// PDFium, from the module the runner compiled once.
func TestPDFiumSecondReading(t *testing.T) {
	r := pdfiumRunner(t)
	ctx := context.Background()
	broken := brokenXref(warmPDF())
	if _, err := Parse("pdf", broken, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("library: %v", err)
	}
	without := testRunner(t)
	if _, err := without.Run(ctx, "pdf", broken); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("without PDFium: %v", err)
	}
	if err := r.WarmPDFium(ctx); err != nil {
		t.Fatal(err)
	}
	cached, _ := os.ReadDir(r.PDFium)
	if len(cached) == 0 {
		t.Fatal("the warm-up cached nothing")
	}
	start := time.Now()
	doc, err := r.Run(ctx, "pdf", broken)
	if err != nil || !strings.Contains(doc.Text(), "Exorails reads this page to prepare its PDF reader.") {
		t.Fatalf("second reading: %v %v", doc, err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("the cached module took %v", d)
	}
	// Not a PDF at all: PDFium cannot read it either, the library's word.
	if _, err := r.Run(ctx, "pdf", []byte("not a pdf")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("garbage: %v", err)
	}
	// A page with no text (a scan): no text for PDFium either.
	if _, err := r.Run(ctx, "pdf", pdfOfLines(nil)); !errors.Is(err, ErrNoText) {
		t.Fatalf("scan: %v", err)
	}
	// A PDF the library reads never reaches PDFium.
	if doc, err := r.Run(ctx, "pdf", warmPDF()); err != nil || !strings.Contains(doc.Text(), "Exorails reads") {
		t.Fatalf("library reading: %v %v", doc, err)
	}
}

// TestPDFiumLayout: PDFium's characters go through the library's layout,
// so a PDF both read gives the same text: lines, paragraphs, a heading, a
// word cut at the end of a line, accents.
func TestPDFiumLayout(t *testing.T) {
	r := pdfiumRunner(t)
	data := pdfOfLines([]pdfTextLine{
		{X: 72, Y: 720, Size: 18, Text: "Contrat de travail"},
		{X: 72, Y: 690, Size: 11, Text: "Le salarié est engagé à compter du 1er octobre, pour une durée"},
		{X: 72, Y: 676, Size: 11, Text: "indéterminée, au poste de responsable des ventes. La période d'essai"},
		{X: 72, Y: 662, Size: 11, Text: "est de quatre mois, renouvelable une fois par accord exprès des par-"},
		{X: 72, Y: 648, Size: 11, Text: "ties, dans les conditions prévues par la convention collective."},
		{X: 72, Y: 610, Size: 11, Text: "Article 2. Rémunération : 3 200 euros bruts par mois, sur douze mois."},
	})
	lib, err := Parse("pdf", data, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.run(context.Background(), pdfiumKind, data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text() != lib.Text() {
		t.Fatalf("PDFium:\n%s\nlibrary:\n%s", got.Text(), lib.Text())
	}
	for _, want := range []string{"Contrat de travail\n\n", "des parties, dans", "Rémunération : 3 200 euros"} {
		if !strings.Contains(got.Text(), want) {
			t.Fatalf("%q missing:\n%s", want, got.Text())
		}
	}
}

// TestPDFiumUnavailable: a runner whose cache cannot be written keeps the
// library's answer.
func TestPDFiumUnavailable(t *testing.T) {
	if testing.Short() {
		t.Skip("starts PDFium")
	}
	r := testRunner(t)
	r.PDFium = "/proc/exorails-no-such-dir"
	if _, err := r.Run(context.Background(), "pdf", brokenXref(warmPDF())); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("unavailable: %v", err)
	}
}
