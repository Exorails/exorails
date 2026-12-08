package extract

import (
	"math/rand/v2"
	"testing"
	"time"
)

// TestMutations feeds the readers damaged XML and text, calling them
// directly: Parse turns a panic into ErrCorrupt, so a panic here is a bug
// of the reader itself. Every run also has to end quickly.
func TestMutations(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	docx := map[string]string{
		"word/document.xml": `<w:document ` + wNS + `><w:body>` + wPara("Titre1", "Titre") + wPara("", "Un paragraphe.") +
			`<w:tbl><w:tr><w:tc>` + wPara("", "a") + `</w:tc><w:tc>` + wPara("", "b") + `</w:tc></w:tr><w:tr><w:tc>` + wPara("", "1") + `</w:tc><w:tc>` + wPara("", "2") + `</w:tc></w:tr></w:tbl>` +
			`<w:sdt><w:sdtContent>` + wPara("", "contrôle") + `</w:sdtContent></w:sdt></w:body></w:document>`,
		"word/styles.xml": `<w:styles ` + wNS + `>` + frenchStyles + `</w:styles>`,
	}
	pptx := map[string]string{
		"ppt/slides/slide1.xml":            pSlide(pShape("title", "Titre"), pShape("body", "Corps\nSuite")),
		"ppt/slides/_rels/slide1.xml.rels": notesRels(1),
		"ppt/notesSlides/notesSlide1.xml":  pSlide(pShape("body", "Notes")),
	}
	sheet := `<worksheet ` + sNS + `><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" s="1"><v>45000</v></c></row>` +
		`<row r="2"><c r="A2" t="inlineStr"><is><t>x</t></is></c><c r="C2" t="b"><v>1</v></c></row></sheetData></worksheet>`
	xlsx := xlsxFiles([]xlsxTestSheet{{name: "S", xml: sheet}}, `<si><t>Nom</t></si>`, false)
	readers := []struct {
		kind  string
		files map[string]string
		parse func([]byte, *builder) error
	}{
		{"docx", docx, parseDocx},
		{"pptx", pptx, parsePptx},
		{"xlsx", xlsx, parseXlsx},
	}
	mutate := func(s string) string {
		b := []byte(s)
		for range 1 + rng.IntN(6) {
			i := rng.IntN(len(b))
			switch rng.IntN(3) {
			case 0:
				const junk = "<>/=\"' &;:x0\x00\xff"
				b[i] = junk[rng.IntN(len(junk))]
			case 1:
				b = append(b[:i], b[min(len(b), i+1+rng.IntN(20)):]...)
			default:
				j := rng.IntN(len(b))
				b = append(b[:i], append([]byte(string(b[j:min(len(b), j+30)])), b[i:]...)...)
			}
			if len(b) == 0 {
				b = []byte("<")
			}
		}
		return string(b)
	}
	for _, r := range readers {
		for range 300 {
			files := map[string]string{}
			for k, v := range r.files {
				files[k] = v
			}
			for k := range files {
				if rng.IntN(2) == 0 {
					files[k] = mutate(files[k])
				}
			}
			data := zipOf(t, files)
			start := time.Now()
			func() {
				defer func() {
					if x := recover(); x != nil {
						t.Fatalf("%s reader panicked: %v", r.kind, x)
					}
				}()
				_ = r.parse(data, newBuilder(DefaultLimits()))
			}()
			if time.Since(start) > 2*time.Second {
				t.Fatalf("%s reader took %v", r.kind, time.Since(start))
			}
		}
	}
	// Text formats.
	base := "# Titre\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n\n- item\n\n```\ncode\n```\n\nFin ; avec, des \"guillemets\"\n"
	for range 500 {
		s := mutate(base)
		for _, f := range []func([]byte, *builder) error{parseMarkdown, parseCSV, parseTSV, parseText, parseHTML} {
			func() {
				defer func() {
					if x := recover(); x != nil {
						t.Fatalf("text reader panicked on %q: %v", s, x)
					}
				}()
				_ = f([]byte(s), newBuilder(DefaultLimits()))
			}()
		}
	}
}
