package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// platformKinds are test kinds only one platform builds (escape, on
// Linux).
var platformKinds = map[string]func([]byte, io.Writer) int{}

// readerEnv makes the test binary a plain reader of one file (see
// TestMain).
const readerEnv = "EXORAILS_EXTRACT_TEST_READ"

// TestMain lets the test binary act as the extraction child: Runner.Run
// re-executes it with EXORAILS_EXTRACT_CHILD=1. The test-only kinds exist
// only in this binary.
func TestMain(m *testing.M) {
	testKinds = map[string]func([]byte, io.Writer) int{
		// hang never answers: the runner must kill it.
		"hang": func([]byte, io.Writer) int {
			time.Sleep(time.Hour)
			return 0
		},
		// env prints the child's environment and what it applied to itself
		// before reading its input (the sandbox forbids reading /proc now).
		"env": func(_ []byte, w io.Writer) int {
			h := childHardened
			doc := &Doc{Parts: []Part{
				{Kind: Para, Text: strings.Join(os.Environ(), "\n")},
				{Kind: Para, Text: "oom_score_adj=" + h.OOMScoreAdj},
				{Kind: Para, Text: fmt.Sprintf("memory=%d cpu=%d dumpable=%v sandbox=%v", h.Memory, h.CPU, h.Dumpable, h.Sandbox)},
			}}
			return writeChild(w, doc, nil)
		},
		// hog allocates 1 GiB and keeps it, then answers.
		"hog": func(_ []byte, w io.Writer) int {
			var keep [][]byte
			for range 128 {
				b := make([]byte, 8<<20)
				for i := 0; i < len(b); i += 4096 {
					b[i] = 1
				}
				keep = append(keep, b)
			}
			return writeChild(w, &Doc{Parts: []Part{{Kind: Para, Text: fmt.Sprintf("kept %d MiB", len(keep)*8)}}}, nil)
		},
		// spin burns CPU and never answers.
		"spin": func([]byte, io.Writer) int {
			n := 0
			for {
				n++
			}
		},
		// flood prints more than the parent accepts.
		"flood": func(_ []byte, w io.Writer) int {
			chunk := bytes.Repeat([]byte("x"), 1<<20)
			for range 20 {
				if _, err := w.Write(chunk); err != nil {
					return 1
				}
			}
			return 0
		},
		// crash dies without an answer.
		"crash": func([]byte, io.Writer) int { return 3 },
	}
	for k, f := range platformKinds {
		testKinds[k] = f
	}
	// A plain process of the same user, neither a child nor sandboxed:
	// it reads the file it is given and prints what it got.
	if path := os.Getenv(readerEnv); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Print("error: ", err)
			os.Exit(0)
		}
		fmt.Printf("read %d bytes", len(b))
		os.Exit(0)
	}
	MaybeChild()
	os.Exit(m.Run())
}

func TestKindOf(t *testing.T) {
	cases := []struct{ mime, name, want string }{
		{"application/vnd.openxmlformats-officedocument.wordprocessingml.document", "a", "docx"},
		{"application/vnd.openxmlformats-officedocument.presentationml.presentation", "", "pptx"},
		{"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "", "xlsx"},
		{"application/pdf", "", "pdf"},
		{"text/markdown", "", "markdown"},
		{"text/html; charset=utf-8", "", "html"},
		{"text/csv", "", "csv"},
		{"text/tab-separated-values", "", "tsv"},
		{"application/json", "", "text"},
		{"application/x-yaml", "", "text"},
		{"application/octet-stream", "Budget 2026.XLSX", "xlsx"},
		{"", "notes.md", "markdown"},
		{"", "export.tsv", "tsv"},
		{"", "config.yml", "text"},
		{"", "rapport.docm", "docx"},
		{"application/msword", "ancien.doc", ""},
		{"application/vnd.google-apps.document", "Doc", ""},
		{"image/png", "photo.png", ""},
	}
	for _, c := range cases {
		if got := KindOf(c.mime, c.name); got != c.want {
			t.Errorf("KindOf(%q, %q) = %q, want %q", c.mime, c.name, got, c.want)
		}
	}
	for _, k := range []string{"docx", "pptx", "xlsx", "pdf", "markdown", "html", "csv", "tsv", "text", "gdoc", "gsheet", "gslides"} {
		if !Supported(k) {
			t.Errorf("%s must be supported", k)
		}
	}
	for _, k := range []string{"", "other", "folder", "shortcut", "doc"} {
		if Supported(k) {
			t.Errorf("%s must not be supported", k)
		}
	}
	for k, want := range map[string]bool{"docx": true, "pptx": true, "xlsx": true, "pdf": true, "text": false, "markdown": false, "csv": false, "gdoc": false} {
		if Binary(k) != want {
			t.Errorf("Binary(%s) = %v", k, !want)
		}
	}
	if _, err := Parse("gdoc", []byte("x"), Limits{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("an export kind is parsed as its export: %v", err)
	}
}

func TestDecodeText(t *testing.T) {
	const fr = "Préavis de résiliation : 3 mois — « délai »"
	utf16 := func(e unicode.Endianness, bom unicode.BOMPolicy, s string) []byte {
		b, err := unicode.UTF16(e, bom).NewEncoder().Bytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	w1252, err := charmap.Windows1252.NewEncoder().Bytes([]byte("Préavis : 3 mois — « délai » €"))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"utf-8", []byte(fr), fr},
		{"utf-8 with BOM", append([]byte{0xef, 0xbb, 0xbf}, fr...), fr},
		{"utf-16le BOM", utf16(unicode.LittleEndian, unicode.UseBOM, fr), fr},
		{"utf-16be BOM", utf16(unicode.BigEndian, unicode.UseBOM, fr), fr},
		{"utf-16le without BOM", utf16(unicode.LittleEndian, unicode.IgnoreBOM, fr), fr},
		{"utf-16be without BOM", utf16(unicode.BigEndian, unicode.IgnoreBOM, fr), fr},
		{"windows-1252", w1252, "Préavis : 3 mois — « délai » €"},
		{"crlf kept", []byte("a\r\nb"), "a\r\nb"},
	}
	for _, c := range cases {
		got, err := DecodeText(c.in)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	for _, bin := range [][]byte{{0x89, 'P', 'N', 'G', 0, 0, 0, 0x0d}, bytes.Repeat([]byte{1, 2, 3, 'a'}, 100)} {
		if _, err := DecodeText(bin); !errors.Is(err, ErrUnsupported) {
			t.Errorf("binary bytes decoded as text: %v", err)
		}
	}
}

func parts(t *testing.T, kind string, data []byte, lim Limits) *Doc {
	t.Helper()
	d, err := Parse(kind, data, lim)
	if err != nil {
		t.Fatalf("Parse %s: %v", kind, err)
	}
	if d.Chars != CountChars(d.Parts) {
		t.Fatalf("Chars %d, counted %d", d.Chars, CountChars(d.Parts))
	}
	return d
}

func TestText(t *testing.T) {
	in := "  Contrat de prestation\r\n\r\n\r\nArticle 1 :\tObjet\u00a0du contrat.\n  indenté: oui\n\n\n\nFin\x07 du texte\u200b.\n"
	d := parts(t, "text", []byte(in), Limits{})
	want := []Part{
		{Kind: Para, Text: "  Contrat de prestation"},
		{Kind: Para, Text: "Article 1 :\tObjet du contrat.\n  indenté: oui"},
		{Kind: Para, Text: "Fin du texte."},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("text parts:\n%#v\nwant\n%#v", d.Parts, want)
	}
	if _, err := Parse("text", []byte(" \n\t\n"), Limits{}); !errors.Is(err, ErrNoText) {
		t.Fatalf("blank text: %v", err)
	}
	if _, err := Parse("text", []byte("abc\x00def"), Limits{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("binary text: %v", err)
	}
	// Windows-1252 and UTF-16 files read as text.
	w, _ := charmap.Windows1252.NewEncoder().Bytes([]byte("Délai de préavis"))
	if d := parts(t, "text", w, Limits{}); d.Parts[0].Text != "Délai de préavis" {
		t.Fatalf("windows-1252: %q", d.Parts[0].Text)
	}
	u, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte("Délai de préavis"))
	if d := parts(t, "text", u, Limits{}); d.Parts[0].Text != "Délai de préavis" {
		t.Fatalf("utf-16: %q", d.Parts[0].Text)
	}
}

func TestMaxChars(t *testing.T) {
	in := strings.Repeat("Un paragraphe de texte assez long pour compter.\n\n", 100)
	d := parts(t, "text", []byte(in), Limits{MaxChars: 120})
	if !d.Truncated || d.Chars > 120 || d.Chars < 100 {
		t.Fatalf("truncated %v, chars %d", d.Truncated, d.Chars)
	}
	for _, p := range d.Parts {
		if strings.ContainsRune(p.Text, '\ufffd') {
			t.Fatal("a cut split a character")
		}
	}
	// Within the budget, nothing is truncated.
	if d := parts(t, "text", []byte("court"), Limits{MaxChars: 5}); d.Truncated || d.Chars != 5 {
		t.Fatalf("exact budget: %+v", d)
	}
	if _, err := Parse("text", make([]byte, 11), Limits{MaxBytes: 10}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over MaxBytes: %v", err)
	}
}

func TestHTML(t *testing.T) {
	// The connectors' reader, moved unchanged.
	if got := HTMLToText("<html><head><title>x</title></head><div>Hello&nbsp;<b>Ada</b>,<br/>see <a href='x'>this</a>.</div><style>p{}</style><!-- c --><p>Bye</p><table><tr><td>a</td><td>b</td></tr></table>"); got != "Hello Ada,\nsee this.\n\nBye\n\na b" {
		t.Fatalf("HTMLToText: %q", got)
	}
	d := parts(t, "html", []byte("<html><body><h1>Politique</h1><p>Le t&eacute;l&eacute;travail est <b>autoris&eacute;</b>.</p><script>alert(1)</script><p>Deux jours.</p></body></html>"), Limits{})
	var texts []string
	for _, p := range d.Parts {
		texts = append(texts, p.Text)
	}
	if got := strings.Join(texts, "|"); got != "Politique|Le télétravail est autorisé.|Deux jours." {
		t.Fatalf("html: %q", got)
	}
}

func TestMarkdown(t *testing.T) {
	md := strings.Join([]string{
		"# **Politique de télétravail**",
		"",
		"Texte d'introduction avec un [lien](https://docs.google.com/document/d/abc/edit) et 1\\. un échappement.",
		"Suite du même paragraphe.",
		"",
		"![][image1]",
		"",
		"## Jours autorisés",
		"",
		"- Deux jours par semaine",
		"- Pas le lundi",
		"  (sauf accord)",
		"1. Premier point numéroté",
		"",
		"| Équipe | Jours |",
		"| :---- | ----: |",
		"| Support | 2 |",
		"| Ventes \\| terrain | 1 |",
		"",
		"```",
		"  code indenté",
		"```",
		"",
		"Sous-titre",
		"----------",
		"",
		"> Une citation.",
		"",
		"[image1]: <data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk>",
	}, "\n")
	d := parts(t, "markdown", []byte(md), Limits{})
	want := []Part{
		{Kind: Heading, Level: 1, Text: "Politique de télétravail"},
		{Kind: Para, Text: "Texte d'introduction avec un lien et 1. un échappement.\nSuite du même paragraphe."},
		{Kind: Heading, Level: 2, Text: "Jours autorisés"},
		{Kind: Para, Text: "- Deux jours par semaine"},
		{Kind: Para, Text: "- Pas le lundi\n(sauf accord)"},
		{Kind: Para, Text: "1. Premier point numéroté"},
		{Kind: Table, Locator: "table 1", Header: []string{"Équipe", "Jours"}, Rows: [][]string{{"Support", "2"}, {"Ventes | terrain", "1"}}},
		{Kind: Para, Text: "  code indenté"},
		{Kind: Heading, Level: 2, Text: "Sous-titre"},
		{Kind: Para, Text: "Une citation."},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		got, _ := json.MarshalIndent(d.Parts, "", " ")
		t.Fatalf("markdown parts:\n%s", got)
	}
	if strings.Contains(md, "data:") && strings.Contains(d.Text(), "base64") {
		t.Fatal("an inlined image reached the text")
	}
}

func TestDelimited(t *testing.T) {
	csvData := "Nom;Montant;Commentaire\n\"Dupont; Jean\";1200,50;\"ligne\nsur deux lignes\"\nMartin;900;\n\n;;\n"
	d := parts(t, "csv", []byte(csvData), Limits{})
	want := []Part{{Kind: Table, Header: []string{"Nom", "Montant", "Commentaire"},
		Rows: [][]string{{"Dupont; Jean", "1200,50", "ligne sur deux lignes"}, {"Martin", "900"}}, RowStart: 2}}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("csv: %#v", d.Parts)
	}
	// Commas, no header (the first row holds numbers).
	d = parts(t, "csv", []byte("1,alpha\n2,beta\n"), Limits{})
	if p := d.Parts[0]; p.Header != nil || p.RowStart != 1 || len(p.Rows) != 2 {
		t.Fatalf("csv without header: %#v", p)
	}
	// TSV: no quoting, tabs only.
	d = parts(t, "tsv", []byte("Clé\tValeur\n\"a\tb\"c\n"), Limits{})
	if p := d.Parts[0]; !reflect.DeepEqual(p.Rows, [][]string{{`"a`, `b"c`}}) {
		t.Fatalf("tsv: %#v", p)
	}
	// Row and cell caps.
	var big strings.Builder
	big.WriteString("A,B\n")
	for i := range 50 {
		big.WriteString(strings.Repeat("x", 10) + "," + strings.Repeat("é", 400) + "\n")
		_ = i
	}
	d = parts(t, "csv", []byte(big.String()), Limits{MaxRows: 20, MaxCell: 50})
	p := d.Parts[0]
	if !d.Truncated || len(p.Rows) != 20 || runeCount(p.Rows[0][1]) != 50 || !strings.HasSuffix(p.Rows[0][1], "…") {
		t.Fatalf("caps: truncated %v, %d rows, cell %d runes", d.Truncated, len(p.Rows), runeCount(p.Rows[0][1]))
	}
}

func TestDocText(t *testing.T) {
	d := &Doc{Parts: []Part{
		{Kind: Heading, Level: 2, Text: "Article 7"},
		{Kind: Para, Text: "Le préavis est de trois mois."},
		{Kind: Table, Locator: "table 1", Header: []string{"A", "B"}, Rows: [][]string{{"1", "2"}, nil, {"3", ""}}},
		{Kind: Table, Locator: "Budget", Header: []string{"Poste"}, Rows: [][]string{{"Loyer"}}, RowStart: 2},
		{Kind: Slide, Locator: "slide 3", Text: "Résultats", Notes: "Insister."},
		{Kind: Page, Locator: "p. 4", Text: "Texte de la page."},
	}}
	want := "## Article 7\n\nLe préavis est de trois mois.\n\nA | B\n1 | 2\n3\n\nSheet: Budget\nPoste\nLoyer\n\n" +
		"--- slide 3 ---\nRésultats\nNotes: Insister.\n\n--- p. 4 ---\nTexte de la page."
	if got := d.Text(); got != want {
		t.Fatalf("Text:\n%s", got)
	}
	var none *Doc
	if none.Text() != "" {
		t.Fatal("nil document")
	}
}

// TestOneLineCSVIsBounded: a delimited file of one 24 MiB line, or with a
// quote that never closes, costs about its own size to read, and yields
// one row of MaxCols cells marked truncated.
func TestOneLineCSVIsBounded(t *testing.T) {
	cases := map[string]string{
		"csv":          strings.Repeat("1,", 12<<20),
		"tsv":          strings.Repeat("1\t", 12<<20),
		"csv unclosed": "x,\"" + strings.Repeat("a,b\n", 6<<20),
	}
	for name, data := range cases {
		kind := strings.Fields(name)[0]
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		d, err := Parse(kind, []byte(data), Limits{})
		runtime.ReadMemStats(&after)
		if err != nil || !d.Truncated || len(d.Parts) != 1 {
			t.Fatalf("%s: %+v %v", name, d, err)
		}
		if p := d.Parts[0]; name != "csv unclosed" && (len(p.Rows) != 1 || len(p.Rows[0]) != DefaultLimits().MaxCols) {
			t.Fatalf("%s: rows %d, cells %d", name, len(p.Rows), len(p.Rows[0]))
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 200<<20 {
			t.Fatalf("%s: reading one line allocated %d MiB", name, grew>>20)
		}
	}
}

// TestBoundRecords: a record longer than the bound keeps its first bytes,
// closes the quoted field it was cut in, and leaves the next records as
// they were; quotes follow encoding/csv (a quote inside an unquoted field
// is a character, "" inside a quoted one is a quote).
func TestBoundRecords(t *testing.T) {
	in := "a,\"bcdef\nghij\",k\nnext,row\nx\"y,z\n\"q\"\"r\",s\n"
	out, cut := boundRecords(in, ',', 8)
	if !cut || out != "a,\"bcdef\"\nnext,row\nx\"y,z\n\"q\"\"r\",s\n" {
		t.Fatalf("%v %q", cut, out)
	}
	r := csv.NewReader(strings.NewReader(out))
	r.LazyQuotes = true
	recs, err := r.ReadAll()
	if err != nil || !reflect.DeepEqual(recs, [][]string{{"a", "bcdef"}, {"next", "row"}, {"x\"y", "z"}, {"q\"r", "s"}}) {
		t.Fatalf("%q %v", recs, err)
	}
	if out, cut := boundRecords("é,é\n", ',', 2); !cut || out != "é\n" {
		t.Fatalf("on a character boundary: %v %q", cut, out)
	}
	short := "a,b\n\"c\nd\",e\n"
	if out, cut := boundRecords(short, ',', 100); cut || out != short {
		t.Fatalf("nothing to cut: %v %q", cut, out)
	}
	// A long cell followed by others, under the real bound: kept whole.
	long := "A,B,C\n\"" + strings.Repeat("x", 200_000) + "\",b,c\n"
	d := parts(t, "csv", []byte(long), Limits{})
	if p := d.Parts[0]; len(p.Rows) != 1 || len(p.Rows[0]) != 3 || p.Rows[0][2] != "c" || d.Truncated {
		t.Fatalf("a long cell: truncated %v, %d cells", d.Truncated, len(p.Rows[0]))
	}
}
