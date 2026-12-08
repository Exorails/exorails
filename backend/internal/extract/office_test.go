package extract

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// zipOf builds a zip package from part names and contents.
func zipOf(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, files[n]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func dump(p []Part) string {
	b, _ := json.MarshalIndent(p, "", " ")
	return string(b)
}

const wNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
	`xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006" ` +
	`xmlns:wps="http://schemas.microsoft.com/office/word/2010/wordprocessingShape" ` +
	`xmlns:v="urn:schemas-microsoft-com:vml" ` +
	`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"`

func wPara(style, text string) string {
	ppr := ""
	if style != "" {
		ppr = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	return `<w:p>` + ppr + `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r></w:p>`
}

func docxOf(t testing.TB, body string, styles string) []byte {
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"word/document.xml":   `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document ` + wNS + `><w:body>` + body + `<w:sectPr><w:pgSz w:w="11906"/></w:sectPr></w:body></w:document>`,
	}
	if styles != "" {
		files["word/styles.xml"] = `<?xml version="1.0" encoding="UTF-8"?><w:styles ` + wNS + `>` + styles + `</w:styles>`
	}
	return zipOf(t, files)
}

// frenchStyles are the styles of a Word document written in French: the
// ids are localized, the built-in names are not.
const frenchStyles = `
<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>
<w:style w:type="paragraph" w:styleId="Titre1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Titre2"><w:name w:val="heading 2"/><w:basedOn w:val="Normal"/></w:style>
<w:style w:type="paragraph" w:styleId="Titre"><w:name w:val="Title"/></w:style>
<w:style w:type="paragraph" w:styleId="TitreMaison"><w:name w:val="Titre maison"/><w:basedOn w:val="Titre1"/></w:style>
<w:style w:type="paragraph" w:styleId="Plan"><w:name w:val="Plan"/><w:pPr><w:outlineLvl w:val="2"/></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="TM1"><w:name w:val="toc 1"/></w:style>
<w:style w:type="character" w:styleId="Heading1Char"><w:name w:val="Heading 1 Char"/></w:style>
<w:style w:type="paragraph" w:styleId="Listepuces"><w:name w:val="List Bullet"/><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="Listepuces2"><w:name w:val="List Bullet 2"/><w:basedOn w:val="Listepuces"/></w:style>
`

func TestDocx(t *testing.T) {
	body := wPara("Titre", "Contrat de travail") +
		wPara("TM1", "Article 1 — Durée\t3") +
		`<w:p><w:r><w:t>Le sala</w:t></w:r><w:r><w:rPr><w:b/></w:rPr><w:t xml:space="preserve">rié est </w:t></w:r>` +
		`<w:del w:id="1"><w:r><w:delText>provisoirement </w:delText></w:r></w:del>` +
		`<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText> HYPERLINK "https://x" </w:instrText></w:r><w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
		`<w:r><w:t>engagé</w:t></w:r><w:r><w:fldChar w:fldCharType="end"/></w:r><w:r><w:t>.</w:t><w:br/><w:t>Deuxième ligne.</w:t></w:r></w:p>` +
		wPara("Titre1", "Article 1 — Durée") +
		wPara("TitreMaison", "Clause maison") +
		wPara("Plan", "Niveau trois par le plan") +
		wPara("Heading4", "Niveau quatre sans style défini") +
		`<w:p><w:pPr><w:outlineLvl w:val="1"/></w:pPr><w:r><w:t>Niveau deux direct</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="3"/></w:numPr></w:pPr><w:r><w:t>premier point</w:t></w:r></w:p>` +
		wPara("Listepuces", "puce par le style") + wPara("Listepuces2", "puce héritée") +
		`<w:tbl><w:tblPr><w:tblW w:w="0"/></w:tblPr><w:tblGrid><w:gridCol/></w:tblGrid>` +
		`<w:tr><w:tc><w:tcPr/><w:p><w:r><w:t>Poste</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>Salaire</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>Développeur</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>50 000 €</w:t></w:r></w:p><w:p><w:r><w:t>brut</w:t></w:r></w:p></w:tc></w:tr>` +
		`</w:tbl>` +
		`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>Cadre de mise en page.</w:t></w:r></w:p><w:p><w:r><w:t>Second paragraphe du cadre.</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
		`<w:p><w:r><w:t>Ancre</w:t></w:r><w:r><mc:AlternateContent><mc:Choice Requires="wps"><w:drawing><wps:wsp><wps:txbx><w:txbxContent>` +
		wPara("", "Encadré important") +
		`</w:txbxContent></wps:txbx></wps:wsp></w:drawing></mc:Choice><mc:Fallback><w:pict><v:shape><v:textbox><w:txbxContent>` +
		wPara("", "Encadré important") +
		`</w:txbxContent></v:textbox></v:shape></w:pict></mc:Fallback></mc:AlternateContent></w:r></w:p>` +
		`<w:sdt><w:sdtPr><w:docPartObj><w:docPartGallery w:val="Table of Contents"/></w:docPartObj></w:sdtPr><w:sdtContent>` +
		wPara("", "Sommaire ....... 2") + `</w:sdtContent></w:sdt>` +
		`<w:sdt><w:sdtPr><w:alias w:val="Client"/></w:sdtPr><w:sdtContent>` + wPara("", "Contenu du contrôle") + `</w:sdtContent></w:sdt>` +
		`<w:p><w:r><w:t xml:space="preserve">   </w:t></w:r></w:p>`
	d := parts(t, "docx", docxOf(t, body, frenchStyles), Limits{})
	want := []Part{
		{Kind: Heading, Level: 1, Text: "Contrat de travail"},
		{Kind: Para, Text: "Le salarié est engagé.\nDeuxième ligne."},
		{Kind: Heading, Level: 1, Text: "Article 1 — Durée"},
		{Kind: Heading, Level: 1, Text: "Clause maison"},
		{Kind: Heading, Level: 3, Text: "Niveau trois par le plan"},
		{Kind: Heading, Level: 4, Text: "Niveau quatre sans style défini"},
		{Kind: Heading, Level: 2, Text: "Niveau deux direct"},
		{Kind: Para, Text: "- premier point"},
		{Kind: Para, Text: "- puce par le style"},
		{Kind: Para, Text: "- puce héritée"},
		{Kind: Table, Locator: "table 1", Header: []string{"Poste", "Salaire"}, Rows: [][]string{{"Développeur", "50 000 € brut"}}},
		{Kind: Para, Text: "Cadre de mise en page."},
		{Kind: Para, Text: "Second paragraphe du cadre."},
		{Kind: Para, Text: "Ancre"},
		{Kind: Para, Text: "Encadré important"},
		{Kind: Para, Text: "Contenu du contrôle"},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("docx parts:\n%s", dump(d.Parts))
	}

	// Without styles.xml, the English and French style ids still make
	// headings.
	d = parts(t, "docx", docxOf(t, wPara("Heading1", "Introduction")+wPara("Titre2", "Contexte")+wPara("Normal", "Texte."), ""), Limits{})
	if !reflect.DeepEqual(d.Parts, []Part{{Kind: Heading, Level: 1, Text: "Introduction"}, {Kind: Heading, Level: 2, Text: "Contexte"}, {Kind: Para, Text: "Texte."}}) {
		t.Fatalf("docx without styles:\n%s", dump(d.Parts))
	}
}

func TestDocxProseTable(t *testing.T) {
	long := strings.Repeat("Le préavis est de trois mois pour les cadres. ", 10)
	row := func(a, b string) string {
		return `<w:tr><w:tc>` + wPara("", a) + `</w:tc><w:tc>` + wPara("", b) + `</w:tc></w:tr>`
	}
	body := `<w:tbl>` + row("Article", "Texte") + row("7", long) + row("8", "Court.") + `</w:tbl>`
	d := parts(t, "docx", docxOf(t, body, ""), Limits{})
	want := []Part{
		{Kind: Para, Text: "Article: 7\nTexte: " + strings.TrimSpace(long)},
		{Kind: Para, Text: "Article: 8\nTexte: Court."},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("a table of prose keeps every word:\n%s", dump(d.Parts))
	}
}

func TestDocxErrors(t *testing.T) {
	if _, err := Parse("docx", []byte("not a zip"), Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("not a zip: %v", err)
	}
	if _, err := Parse("docx", zipOf(t, map[string]string{"x.xml": "<x/>"}), Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("no document part: %v", err)
	}
	// An image-only document has no text.
	if _, err := Parse("docx", docxOf(t, `<w:p><w:r><w:drawing/></w:r></w:p>`, ""), Limits{}); !errors.Is(err, ErrNoText) {
		t.Fatalf("no text: %v", err)
	}
	// Broken XML after some text keeps the text, marked truncated.
	broken := zipOf(t, map[string]string{"word/document.xml": `<w:document ` + wNS + `><w:body>` + wPara("", "Début lisible.") + `<w:p><w:r><w:t>coupé`})
	d := parts(t, "docx", broken, Limits{})
	if !d.Truncated || d.Parts[0].Text != "Début lisible." {
		t.Fatalf("broken XML: %+v", d)
	}
	// A password-protected Office file is an OLE container holding an
	// encrypted package; a legacy .doc is an OLE container too.
	ole := append(append([]byte{}, cfbMagic...), make([]byte, 504)...)
	if _, err := Parse("docx", append(ole, utf16le("EncryptedPackage")...), Limits{}); !errors.Is(err, ErrEncrypted) {
		t.Fatalf("encrypted Office file: %v", err)
	}
	if _, err := Parse("xlsx", ole, Limits{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("legacy binary: %v", err)
	}
}

// TestZipBomb: a package that decompresses beyond the budget is stopped,
// by the declared size of one part or by the running total of several.
func TestZipBomb(t *testing.T) {
	var body bytes.Buffer
	body.WriteString(`<w:document ` + wNS + `><w:body>`)
	for body.Len() < 101<<20 {
		body.WriteString(`<w:p/><w:p/><w:p/><w:p/><w:p/><w:p/><w:p/><w:p/>`)
	}
	body.WriteString(`</w:body></w:document>`)
	bomb := zipOf(t, map[string]string{"word/document.xml": body.String()})
	if len(bomb) > 2<<20 {
		t.Fatalf("the bomb is not a bomb: %d bytes", len(bomb))
	}
	start := time.Now()
	if _, err := Parse("docx", bomb, Limits{}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("zip bomb: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the bomb was read: %v", time.Since(start))
	}
	// Several parts, each under the budget, together over it.
	sheet := `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		strings.Repeat(`<row/>`, 60000) + `</sheetData></worksheet>`
	files := xlsxFiles([]xlsxTestSheet{{name: "A", xml: sheet}, {name: "B", xml: sheet}, {name: "C", xml: sheet}}, "", false)
	lim := Limits{MaxZipBytes: 2 * int64(len(sheet)+len(sheet)/2)}
	if _, err := Parse("xlsx", zipOf(t, files), lim); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("running total: %v", err)
	}
	// Too many entries.
	many := map[string]string{}
	for i := range 20 {
		many[fmt.Sprintf("f%d.xml", i)] = "<x/>"
	}
	if _, err := Parse("docx", zipOf(t, many), Limits{MaxZipEntries: 10}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("entries: %v", err)
	}
}

const pNS = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
	`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
	`xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"`

func pShape(ph, text string) string {
	nv := `<p:nvSpPr><p:cNvPr id="2" name="x"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>`
	if ph != "" {
		nv = `<p:nvSpPr><p:cNvPr id="2" name="x"/><p:cNvSpPr/><p:nvPr><p:ph type="` + ph + `"/></p:nvPr></p:nvSpPr>`
	}
	var paras string
	for _, line := range strings.Split(text, "\n") {
		paras += `<a:p><a:r><a:rPr lang="fr-FR"/><a:t>` + line + `</a:t></a:r></a:p>`
	}
	return `<p:sp>` + nv + `<p:spPr/><p:txBody><a:bodyPr/>` + paras + `</p:txBody></p:sp>`
}

func pSlide(shapes ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><p:sld ` + pNS + `><p:cSld><p:spTree><p:nvGrpSpPr/><p:grpSpPr/>` +
		strings.Join(shapes, "") + `</p:spTree></p:cSld></p:sld>`
}

func notesRels(n int) string {
	return `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>` +
		fmt.Sprintf(`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notesSlide%d.xml"/>`, n) +
		`</Relationships>`
}

func TestPptx(t *testing.T) {
	table := `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="4" name="t"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr>` +
		`<a:graphic><a:graphicData><a:tbl><a:tr><a:tc><a:txBody><a:p><a:r><a:t>Trimestre</a:t></a:r></a:p></a:txBody></a:tc>` +
		`<a:tc><a:txBody><a:p><a:r><a:t>Chiffre</a:t></a:r></a:p></a:txBody></a:tc></a:tr>` +
		`<a:tr><a:tc><a:txBody><a:p><a:r><a:t>T1</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>1,2 M€</a:t></a:r></a:p></a:txBody></a:tc></a:tr>` +
		`</a:tbl></a:graphicData></a:graphic></p:graphicFrame>`
	group := `<p:grpSp><p:nvGrpSpPr/><p:grpSpPr/>` + pShape("", "Dans un groupe") + `</p:grpSp>`
	files := map[string]string{
		// Presentation order: slide 2's part comes first.
		"ppt/presentation.xml": `<p:presentation ` + pNS + `><p:sldIdLst><p:sldId id="256" r:id="rId3"/><p:sldId id="257" r:id="rId2"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/>` +
			`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="/ppt/slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":                 pSlide(pShape("body", "Deuxième diapositive"), pShape("title", "Résultats"), table, pShape("sldNum", "2"), pShape("ftr", "Confidentiel")),
		"ppt/slides/slide2.xml":                 pSlide(pShape("ctrTitle", "Bilan 2026"), pShape("subTitle", "Direction financière"), group),
		"ppt/slides/_rels/slide1.xml.rels":      notesRels(7),
		"ppt/notesSlides/notesSlide7.xml":       pSlide(pShape("sldImg", ""), pShape("body", "Insister sur le T1.\nRappeler la marge."), pShape("sldNum", "2")),
		"ppt/slideLayouts/slideLayout1.xml":     pSlide(pShape("title", "Titre du masque")),
		"ppt/slideMasters/slideMaster1.xml":     pSlide(pShape("body", "Texte du masque")),
		"ppt/notesMasters/notesMaster1.xml":     pSlide(pShape("body", "Masque des notes")),
		"docProps/app.xml":                      `<Properties/>`,
		"ppt/slides/_rels/slide2.xml.rels":      `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`,
		"ppt/notesSlides/_rels/notesSlide7.xml": ``,
	}
	d := parts(t, "pptx", zipOf(t, files), Limits{})
	want := []Part{
		{Kind: Slide, Locator: "slide 1", Text: "Bilan 2026\nDirection financière\nDans un groupe"},
		{Kind: Slide, Locator: "slide 2", Text: "Résultats\nDeuxième diapositive\nTrimestre | Chiffre\nT1 | 1,2 M€", Notes: "Insister sur le T1.\nRappeler la marge."},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("pptx parts:\n%s", dump(d.Parts))
	}

	// Without presentation.xml, slides come in number order (10 after 9).
	files = map[string]string{}
	for _, n := range []int{10, 2, 9, 1} {
		files[fmt.Sprintf("ppt/slides/slide%d.xml", n)] = pSlide(pShape("title", fmt.Sprintf("Diapo %d", n)))
	}
	d = parts(t, "pptx", zipOf(t, files), Limits{})
	var got []string
	for _, p := range d.Parts {
		got = append(got, p.Locator+"="+p.Text)
	}
	if strings.Join(got, ",") != "slide 1=Diapo 1,slide 2=Diapo 2,slide 3=Diapo 9,slide 4=Diapo 10" {
		t.Fatalf("slide order: %v", got)
	}
}

// Spreadsheet fixtures.

type xlsxTestSheet struct {
	name, state, xml string
	chart            bool
}

const sNS = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`

func xlsxFiles(sheets []xlsxTestSheet, sharedStrings string, date1904 bool) map[string]string {
	files := map[string]string{}
	var list, rels strings.Builder
	for i, s := range sheets {
		id := fmt.Sprintf("rId%d", i+1)
		state := ""
		if s.state != "" {
			state = ` state="` + s.state + `"`
		}
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d"%s r:id="%s"/>`, s.name, i+1, state, id)
		typ, target := "worksheet", fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		if s.chart {
			typ, target = "chartsheet", fmt.Sprintf("chartsheets/sheet%d.xml", i+1)
		}
		fmt.Fprintf(&rels, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"/>`, id, typ, target)
		files["xl/"+target] = s.xml
	}
	pr := `<workbookPr/>`
	if date1904 {
		pr = `<workbookPr date1904="1"/>`
	}
	files["xl/workbook.xml"] = `<workbook ` + sNS + `>` + pr + `<sheets>` + list.String() + `</sheets><definedNames><definedName name="x">A1</definedName></definedNames></workbook>`
	files["xl/_rels/workbook.xml.rels"] = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() +
		`<Relationship Id="rIdS" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`
	files["xl/styles.xml"] = `<styleSheet ` + sNS + `><numFmts count="2"><numFmt numFmtId="164" formatCode="dd/mm/yyyy;@"/><numFmt numFmtId="165" formatCode="0.0%"/>` +
		`<numFmt numFmtId="166" formatCode="#,##0.00\ &quot;€&quot;"/><numFmt numFmtId="167" formatCode="[$-40C]d mmmm yyyy"/></numFmts>` +
		`<cellStyleXfs count="1"><xf numFmtId="14"/></cellStyleXfs>` +
		`<cellXfs count="7"><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="22"/><xf numFmtId="166"/><xf numFmtId="167"/></cellXfs></styleSheet>`
	if sharedStrings != "" {
		files["xl/sharedStrings.xml"] = `<sst ` + sNS + `>` + sharedStrings + `</sst>`
	}
	return files
}

// serial is the 1900-system date serial of a day.
func serial(y int, m time.Month, d int) int {
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Sub(time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)).Hours() / 24)
}

func TestXlsx(t *testing.T) {
	shared := `<si><t>Poste</t></si><si><t>Montant</t></si><si><r><t>Date</t></r><r><rPr><b/></rPr><t xml:space="preserve"> d'effet</t></r><rPh><t>ignoré</t></rPh></si>` +
		`<si><t>Taux</t></si><si><t>Loyer</t></si><si><t>Assurance
multirisque</t></si>`
	day := serial(2026, time.September, 24)
	budget := `<worksheet ` + sNS + `><dimension ref="A1:F9"/><sheetData>` +
		`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="s"><v>2</v></c><c r="D1" t="s"><v>3</v></c></row>` +
		fmt.Sprintf(`<row r="2"><c r="A2" t="s"><v>4</v></c><c r="B2" s="5"><v>1250.5</v></c><c r="C2" s="1"><v>%d</v></c><c r="D2" s="3"><v>0.125</v></c></row>`, day) +
		fmt.Sprintf(`<row r="3"><c r="A3" t="s"><v>5</v></c><c r="B3"><f>B2*0.1</f><v>125.05000000000001</v></c><c r="C3" s="4"><v>%d.75</v></c><c r="D3" t="e"><v>#DIV/0!</v></c></row>`, day) +
		`<row r="5"><c r="A5" t="inlineStr"><is><t>Ligne après un blanc</t></is></c><c r="B5" t="b"><v>1</v></c><c r="C5" s="6"><v>45000</v></c><c r="F5" t="str"><v>formule texte</v></c></row>` +
		`<row r="40"><c r="A40" t="inlineStr"><is><r><t>Loin</t></r><r><t>tain</t></r></is></c><c r="C40" s="2"><v>0.5</v></c></row>` +
		`</sheetData><mergeCells count="1"><mergeCell ref="A1:B1"/></mergeCells></worksheet>`
	hidden := `<worksheet ` + sNS + `><sheetData><row r="1"><c r="A1"><v>42</v></c><c r="B1" t="inlineStr"><is><t>visible car masquée</t></is></c></row></sheetData></worksheet>`
	secret := `<worksheet ` + sNS + `><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>très caché</t></is></c></row></sheetData></worksheet>`
	files := xlsxFiles([]xlsxTestSheet{
		{name: "Budget", xml: budget},
		{name: "Graphique", chart: true, xml: `<chartsheet/>`},
		{name: "Masquée", state: "hidden", xml: hidden},
		{name: "Secret", state: "veryHidden", xml: secret},
	}, shared, false)
	d := parts(t, "xlsx", zipOf(t, files), Limits{})
	header := []string{"Poste", "Montant", "Date d'effet", "Taux"}
	want := []Part{
		{Kind: Table, Locator: "Budget", Header: header, RowStart: 2, Rows: [][]string{
			{"Loyer", "1250.5", "2026-09-24", "12.5%"},
			{"Assurance multirisque", "125.05", "2026-09-24 18:00", "#DIV/0!"},
			nil,
			{"Ligne après un blanc", "TRUE", "2023-03-15", "", "", "formule texte"},
		}},
		{Kind: Table, Locator: "Budget", Header: header, RowStart: 40, Rows: [][]string{{"Lointain", "", "12:00"}}},
		{Kind: Table, Locator: "Masquée", RowStart: 1, Rows: [][]string{{"42", "visible car masquée"}}},
	}
	if !reflect.DeepEqual(d.Parts, want) {
		t.Fatalf("xlsx parts:\n%s", dump(d.Parts))
	}

	// The 1904 date system.
	files = xlsxFiles([]xlsxTestSheet{{name: "Mac", xml: `<worksheet ` + sNS + `><sheetData><row r="1"><c r="A1" s="1"><v>0</v></c><c r="B1" s="1"><v>` +
		fmt.Sprint(day-1462) + `</v></c></row></sheetData></worksheet>`}}, "", true)
	d = parts(t, "xlsx", zipOf(t, files), Limits{})
	if got := d.Parts[0].Rows[0]; !reflect.DeepEqual(got, []string{"00:00", "2026-09-24"}) {
		t.Fatalf("1904 system: %v", got)
	}

	// Row, column, cell and sheet caps.
	var rows strings.Builder
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&rows, `<row r="%d"><c r="A%d"><v>%d</v></c><c r="B%d" t="inlineStr"><is><t>%s</t></is></c><c r="Z%d"><v>1</v></c></row>`, i, i, i, i, strings.Repeat("é", 400), i)
	}
	big := `<worksheet ` + sNS + `><sheetData>` + rows.String() + `</sheetData></worksheet>`
	files = xlsxFiles([]xlsxTestSheet{{name: "S1", xml: big}, {name: "S2", xml: big}, {name: "S3", xml: big}}, "", false)
	d = parts(t, "xlsx", zipOf(t, files), Limits{MaxRows: 10, MaxCols: 3, MaxCell: 20, MaxSheets: 2})
	if !d.Truncated || len(d.Parts) != 2 {
		t.Fatalf("caps: truncated %v, %d parts", d.Truncated, len(d.Parts))
	}
	for _, p := range d.Parts {
		if len(p.Rows) != 10 || len(p.Rows[0]) != 2 || runeCount(p.Rows[0][1]) != 20 {
			t.Fatalf("caps: %d rows, row %v", len(p.Rows), p.Rows[0])
		}
	}
}

func TestXlsxFormats(t *testing.T) {
	custom := map[int]string{
		164: `dd/mm/yyyy;@`, 165: `0.0%`, 166: `#,##0.00\ "€"`, 167: `[$-40C]d mmmm yyyy`, 168: `"Jours: "0`,
		169: `h:mm AM/PM`, 170: `[h]:mm:ss`, 171: `#,##0_);[Red](#,##0)`, 172: `0.00E+00`, 173: `General`,
	}
	want := map[int]xlsxFormat{0: xlsxNumber, 9: xlsxPercent, 14: xlsxDate, 22: xlsxDate, 49: xlsxNumber,
		164: xlsxDate, 165: xlsxPercent, 166: xlsxNumber, 167: xlsxDate, 168: xlsxNumber,
		169: xlsxDate, 170: xlsxDate, 171: xlsxNumber, 172: xlsxNumber, 173: xlsxNumber}
	for id, w := range want {
		if got := xlsxFormatOf(id, custom); got != w {
			t.Errorf("format %d (%q): %d, want %d", id, custom[id], got, w)
		}
	}
	for serialValue, w := range map[float64]string{1: "1900-01-01", 59: "1900-02-28", 61: "1900-03-01", 0.25: "06:00", 45000.5: "2023-03-15 12:00", 45000.000011574: "2023-03-15 00:00:01"} {
		if got, _ := excelDate(serialValue, false); got != w {
			t.Errorf("excelDate(%v) = %q, want %q", serialValue, got, w)
		}
	}
	if got := formatNumber(0.1 + 0.2); got != "0.3" {
		t.Errorf("formatNumber: %q", got)
	}
}

// TestDocxNesting: content controls, tables and text boxes nested deeper
// than any real document are skipped, not recursed into.
func TestDocxNesting(t *testing.T) {
	deep := strings.Repeat(`<w:sdt><w:sdtContent>`, 10000) + wPara("", "trop profond") + strings.Repeat(`</w:sdtContent></w:sdt>`, 10000)
	d := parts(t, "docx", docxOf(t, wPara("", "En surface.")+deep, ""), Limits{})
	if len(d.Parts) != 1 || d.Parts[0].Text != "En surface." {
		t.Fatalf("deep nesting: %s", dump(d.Parts))
	}
}

// TestOfficeMainPart: a package whose main part has another name than the
// conventional one is read through its root relationships, and entries
// written with backslashes are found.
func TestOfficeMainPart(t *testing.T) {
	const rootRels = `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document2.xml"/></Relationships>`
	const docRels = `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles2.xml"/></Relationships>`
	data := zipOf(t, map[string]string{
		"_rels/.rels":                   rootRels,
		"word/_rels/document2.xml.rels": docRels,
		"word/document2.xml":            `<?xml version="1.0" encoding="UTF-8"?><w:document ` + wNS + `><w:body>` + wPara("Titre1", "Contrat") + wPara("", "Le salarié est engagé.") + `</w:body></w:document>`,
		"word/styles2.xml":              `<?xml version="1.0" encoding="UTF-8"?><w:styles ` + wNS + `>` + frenchStyles + `</w:styles>`,
	})
	doc, err := Parse("docx", data, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Parts) != 2 || doc.Parts[0].Kind != Heading || doc.Parts[0].Text != "Contrat" || doc.Parts[1].Text != "Le salarié est engagé." {
		t.Fatalf("document2.xml: %s", dump(doc.Parts))
	}
	sheet := `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
		`<row r="1"><c r="A1" t="inlineStr"><is><t>Produit</t></is></c><c r="B1" t="inlineStr"><is><t>Prix</t></is></c></row>` +
		`<row r="2"><c r="A2" t="inlineStr"><is><t>Lampe</t></is></c><c r="B2"><v>42</v></c></row></sheetData></worksheet>`
	book := `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		`<sheets><sheet name="Produits" sheetId="1" r:id="rId1"/></sheets></workbook>`
	bookRels := `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`
	data = zipOf(t, map[string]string{
		`xl\workbook.xml`:            book,
		`xl\_rels\workbook.xml.rels`: bookRels,
		`xl\worksheets\sheet1.xml`:   sheet,
	})
	doc, err = Parse("xlsx", data, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Text(), "Lampe") || !strings.Contains(doc.Text(), "42") {
		t.Fatalf("backslashes: %s", dump(doc.Parts))
	}
}

// TestZipEndMiscounted: a package whose end record puts the central
// directory 36 bytes after where it is (a writer's miscount, read by Excel
// and Google Sheets) is read; one with data before the archive keeps Go's
// own handling.
func TestZipEndMiscounted(t *testing.T) {
	data := docxOf(t, wPara("", "Recherche produit : lampe solaire, 42 ventes par jour."), "")
	end := bytes.LastIndex(data, []byte("PK\x05\x06"))
	broken := bytes.Clone(data)
	binary.LittleEndian.PutUint32(broken[end+16:], binary.LittleEndian.Uint32(broken[end+16:])+36)
	if _, err := zip.NewReader(bytes.NewReader(broken), int64(len(broken))); err == nil {
		zr, _ := zip.NewReader(bytes.NewReader(broken), int64(len(broken)))
		if _, err := zr.File[0].Open(); err == nil {
			t.Fatal("the miscounted package opens without the repair: the test proves nothing")
		}
	}
	doc, err := Parse("docx", broken, Limits{})
	if err != nil || !strings.Contains(doc.Text(), "42 ventes par jour") {
		t.Fatalf("miscounted end: %v %v", doc, err)
	}
	// Data before the archive (a self-extracting file): Go reads it with a
	// positive base offset, the repair does not touch it.
	prefixed := append([]byte("#!/bin/sh\nexit 0\n"), data...)
	if got := zipEndFixed(prefixed); !bytes.Equal(got, prefixed) {
		t.Fatal("a prefixed archive was changed")
	}
	if doc, err := Parse("docx", prefixed, Limits{}); err != nil || !strings.Contains(doc.Text(), "42 ventes") {
		t.Fatalf("prefixed: %v %v", doc, err)
	}
}

// TestZipOffsetsDrift: a package whose entries after one sit 36 bytes
// before where its directory says (a writer counted an extra field it did
// not write: the directory and its end record are off by as much) is read,
// each entry found by its name and checked against its CRC.
func TestZipOffsetsDrift(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name, body string, extra []byte) {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Extra: extra})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, body); err != nil {
			t.Fatal(err)
		}
	}
	add("word/styles.xml", `<?xml version="1.0" encoding="UTF-8"?><w:styles `+wNS+`>`+frenchStyles+`</w:styles>`, append([]byte{0xfe, 0xca, 32, 0}, make([]byte, 32)...))
	add("word/document.xml", `<?xml version="1.0" encoding="UTF-8"?><w:document `+wNS+`><w:body>`+wPara("Titre1", "Recherche produit")+wPara("", "Lampe solaire : 42 ventes par jour.")+`</w:body></w:document>`, nil)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	// The first local header loses its 36 bytes of extra field; the
	// directory keeps counting them.
	pos := bytes.Index(data, localSig)
	nlen, elen := int(binary.LittleEndian.Uint16(data[pos+26:])), int(binary.LittleEndian.Uint16(data[pos+28:]))
	if elen != 36 {
		t.Fatalf("extra field of %d bytes", elen)
	}
	drift := append(bytes.Clone(data[:pos+28]), 0, 0)
	drift = append(drift, data[pos+30:pos+30+nlen]...)
	drift = append(drift, data[pos+30+nlen+elen:]...)
	doc, err := Parse("docx", drift, Limits{})
	if err != nil {
		t.Fatalf("drift: %v (%s)", err, Cause(err))
	}
	if doc.Parts[0].Kind != Heading || !strings.Contains(doc.Text(), "42 ventes par jour") {
		t.Fatalf("drift: %s", dump(doc.Parts))
	}
	// The writer of the real file: the entry's local header holds 36 bytes
	// of extra field it does not count, and the directory points beside it.
	var buf2 bytes.Buffer
	w2 := zip.NewWriter(&buf2)
	w = w2
	add("word/document.xml", `<?xml version="1.0" encoding="UTF-8"?><w:document `+wNS+`><w:body>`+wPara("", "Lampe solaire : 42 ventes par jour.")+`</w:body></w:document>`, append([]byte{0x0a, 0x00, 32, 0}, make([]byte, 32)...))
	if err := w2.Close(); err != nil {
		t.Fatal(err)
	}
	uncounted := bytes.Clone(buf2.Bytes())
	lh := bytes.Index(uncounted, localSig)
	binary.LittleEndian.PutUint16(uncounted[lh+28:], 0) // the extra stays, uncounted
	cd := bytes.Index(uncounted, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(uncounted[cd+42:], binary.LittleEndian.Uint32(uncounted[cd+42:])+36)
	if doc, err := Parse("docx", uncounted, Limits{}); err != nil || !strings.Contains(doc.Text(), "42 ventes par jour") {
		t.Fatalf("uncounted extra: %v (%s)", err, Cause(err))
	}
	// An entry whose data does not match its CRC is refused.
	bad := bytes.Clone(drift)
	i := bytes.Index(bad, []byte("word/document.xml"))
	bad[i+len("word/document.xml")+5] ^= 0xff // a byte of its deflated data
	if _, err := Parse("docx", bad, Limits{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a damaged entry was read: %v", err)
	}
}
