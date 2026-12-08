package extract

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Word documents: word/document.xml read as a token stream. Paragraph
// styles from word/styles.xml say which paragraphs are headings (built-in
// styles keep their English name, "heading 1", whatever the id: "Titre1"
// in French). Headers, footers, comments, footnotes, deleted text, field
// codes and the table of contents are left out.

var (
	docxHeadingNameRe = regexp.MustCompile(`^(?:heading|titre)\s*([1-9])$`)
	docxHeadingIDRe   = regexp.MustCompile(`(?i)^(?:heading|titre)([1-9])$`)
	docxTOCNameRe     = regexp.MustCompile(`^toc\s*[1-9]$`)
	docxTOCIDRe       = regexp.MustCompile(`(?i)^(?:toc|tm)\s*[1-9]$`)
)

// docxMaxDepth bounds nested text boxes, tables and content controls.
const docxMaxDepth = 16

type docxStyles struct {
	level map[string]int  // style id → heading level (0: a body style)
	toc   map[string]bool // table-of-contents entry styles
	list  map[string]bool // list styles (their numbering is in the style)
}

// headingLevel is the level of a paragraph style; the id alone decides for
// a style styles.xml does not define.
func (s docxStyles) headingLevel(id string) int {
	if l, ok := s.level[id]; ok {
		return l
	}
	return docxIDLevel(id)
}

func (s docxStyles) isTOC(id string) bool {
	if t, ok := s.toc[id]; ok {
		return t
	}
	return docxTOCIDRe.MatchString(id)
}

func docxIDLevel(id string) int {
	if m := docxHeadingIDRe.FindStringSubmatch(id); m != nil {
		n, _ := strconv.Atoi(m[1])
		return min(n, 6)
	}
	return 0
}

// readDocxStyles reads the paragraph styles. A missing or broken part
// leaves only the id rule.
func readDocxStyles(z *ooxml, part string) docxStyles {
	type style struct {
		name, basedOn string
		outline       int // -1: none
		numbered      bool
	}
	raw := map[string]*style{}
	if d, c, err := z.decoder(part); err == nil {
		func() {
			defer c.Close()
			var cur *style
			for {
				tok, err := d.Token()
				if err != nil {
					return
				}
				switch t := tok.(type) {
				case xml.StartElement:
					switch t.Name.Local {
					case "style":
						cur = nil
						if attr(t, "type") == "paragraph" || attr(t, "type") == "" {
							cur = &style{outline: -1}
							raw[attr(t, "styleId")] = cur
						}
					case "name":
						if cur != nil {
							cur.name = strings.ToLower(strings.TrimSpace(attr(t, "val")))
						}
					case "basedOn":
						if cur != nil {
							cur.basedOn = attr(t, "val")
						}
					case "outlineLvl":
						if cur != nil {
							if n, err := strconv.Atoi(attr(t, "val")); err == nil {
								cur.outline = n
							}
						}
					case "numId":
						if cur != nil && attr(t, "val") != "0" {
							cur.numbered = true
						}
					case "rPr", "tblPr", "trPr", "tcPr", "tblStylePr", "rsid":
						_ = d.Skip()
					}
				case xml.EndElement:
					if t.Name.Local == "style" {
						cur = nil
					}
				}
			}
		}()
	}
	out := docxStyles{level: map[string]int{}, toc: map[string]bool{}, list: map[string]bool{}}
	var resolve func(id string, depth int) int
	resolve = func(id string, depth int) int {
		s := raw[id]
		if s == nil || depth > 10 {
			return docxIDLevel(id)
		}
		if m := docxHeadingNameRe.FindStringSubmatch(s.name); m != nil {
			n, _ := strconv.Atoi(m[1])
			return min(n, 6)
		}
		switch {
		case s.name == "title" || s.name == "titre":
			return 1
		case s.outline >= 0 && s.outline <= 8:
			return min(s.outline+1, 6)
		case s.outline == 9:
			return 0 // explicitly body text
		}
		if l := docxIDLevel(id); l > 0 {
			return l
		}
		if s.basedOn != "" && s.basedOn != id {
			return resolve(s.basedOn, depth+1)
		}
		return 0
	}
	numbered := func(id string) bool {
		for depth, s := 0, raw[id]; s != nil && depth <= 10; depth, s = depth+1, raw[s.basedOn] {
			if s.numbered {
				return true
			}
		}
		return false
	}
	for id, s := range raw {
		out.level[id] = resolve(id, 0)
		out.toc[id] = docxTOCNameRe.MatchString(s.name) || docxTOCIDRe.MatchString(id)
		out.list[id] = numbered(id)
	}
	return out
}

func parseDocx(data []byte, b *builder) error {
	z, err := openOOXML(data, b.lim)
	if err != nil {
		return err
	}
	doc := z.mainPart("word/document.xml")
	st := readDocxStyles(z, z.related(doc, "/styles", "word/styles.xml"))
	d, c, err := z.decoder(doc)
	if err != nil {
		if err == errMissing {
			return &corruptError{cause: "no document part"}
		}
		return err
	}
	defer c.Close()
	p := &docxParser{d: d, st: st, b: b}
	return settle(p.blocks(0, true), b)
}

type docxParser struct {
	d      *xml.Decoder
	st     docxStyles
	b      *builder
	tables int
}

// isW reports an element of WordprocessingML (transitional or strict).
func isW(n xml.Name) bool { return strings.Contains(n.Space, "wordprocessingml") }

// blocks reads block-level content (paragraphs, tables, content controls)
// until the end of the element whose start was just read, or to the end of
// the part when top is set.
func (p *docxParser) blocks(depth int, top bool) error {
	for level := 1; level > 0; {
		tok, err := p.d.Token()
		if err == io.EOF && top {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "Fallback" || isW(t.Name) && (t.Name.Local == "sectPr" || t.Name.Local == "del" || t.Name.Local == "moveFrom"):
				err = p.d.Skip()
			case isW(t.Name) && t.Name.Local == "p":
				err = p.paragraph(depth)
			case isW(t.Name) && t.Name.Local == "tbl":
				err = p.table(depth)
			case isW(t.Name) && t.Name.Local == "sdt":
				if depth >= docxMaxDepth {
					err = p.d.Skip()
				} else {
					err = p.sdt(depth + 1)
				}
			default:
				level++
			}
		case xml.EndElement:
			level--
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// sdt reads a content control: its content, unless it is a table of
// contents.
func (p *docxParser) sdt(depth int) error {
	toc := false
	for level := 1; level > 0; {
		tok, err := p.d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "docPartGallery":
				if strings.Contains(strings.ToLower(attr(t, "val")), "table of contents") {
					toc = true
				}
				level++
			case "sdtContent":
				if toc {
					err = p.d.Skip()
				} else {
					err = p.blocks(depth, false)
				}
			default:
				level++
			}
		case xml.EndElement:
			level--
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// docxPara is one paragraph as read.
type docxPara struct {
	text    string
	style   string
	list    bool
	outline int      // -1: none
	extra   []string // paragraphs of text boxes anchored in it, in order
}

// paragraph reads a paragraph and adds it: a heading, a list item or a
// paragraph, then the paragraphs of its text boxes.
func (p *docxParser) paragraph(depth int) error {
	para, err := p.readPara(depth)
	if err != nil {
		return err
	}
	text := clean(para.text, false)
	if text != "" && !p.st.isTOC(para.style) {
		level := p.st.headingLevel(para.style)
		if para.outline >= 0 && para.outline <= 8 {
			level = min(para.outline+1, 6)
		} else if para.outline == 9 {
			level = 0
		}
		switch {
		case level > 0:
			err = p.b.text(Heading, level, oneLine(text))
		case para.list || p.st.list[para.style]:
			err = p.b.text(Para, 0, "- "+text)
		default:
			err = p.b.text(Para, 0, text)
		}
		if err != nil {
			return err
		}
	}
	for _, x := range para.extra {
		if err := p.b.text(Para, 0, x); err != nil {
			return err
		}
	}
	return nil
}

// readPara reads a paragraph's text and properties; text boxes inside it
// become extra paragraphs.
func (p *docxParser) readPara(depth int) (docxPara, error) {
	para := docxPara{outline: -1}
	var sb strings.Builder
	inT, inRun, inPPr := false, 0, false
	for level := 1; level > 0; {
		tok, err := p.d.Token()
		if err != nil {
			return para, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if !isW(t.Name) {
				if t.Name.Local == "Fallback" {
					err = p.d.Skip()
				} else {
					level++
				}
				break
			}
			switch t.Name.Local {
			case "pPr":
				inPPr = true
				level++
			case "pStyle":
				para.style = attr(t, "val")
				level++
			case "numPr":
				para.list = true
				level++
			case "outlineLvl":
				if n, err := strconv.Atoi(attr(t, "val")); err == nil && inPPr {
					para.outline = n
				}
				level++
			case "rPr", "tabs", "sdtPr", "del", "moveFrom", "delText", "instrText", "delInstrText":
				err = p.d.Skip()
			case "r":
				inRun++
				level++
			case "t":
				inT = inRun > 0
				level++
			case "tab":
				if inRun > 0 {
					sb.WriteByte(' ')
				}
				level++
			case "br", "cr":
				if inRun > 0 {
					sb.WriteByte('\n')
				}
				level++
			case "noBreakHyphen":
				if inRun > 0 {
					sb.WriteByte('-')
				}
				level++
			case "txbxContent":
				if depth >= docxMaxDepth {
					err = p.d.Skip()
					break
				}
				err = p.textBox(depth+1, &para.extra)
			default:
				level++
			}
		case xml.EndElement:
			level--
			switch t.Name.Local {
			case "t":
				inT = false
			case "r":
				inRun--
			case "pPr":
				inPPr = false
			}
		case xml.CharData:
			if inT {
				sb.Write(t)
			}
		}
		if err != nil {
			return para, err
		}
	}
	para.text = sb.String()
	return para, nil
}

// textBox reads the paragraphs of a text box into out.
func (p *docxParser) textBox(depth int, out *[]string) error {
	for level := 1; level > 0; {
		tok, err := p.d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if isW(t.Name) && t.Name.Local == "p" {
				para, err := p.readPara(depth)
				if err != nil {
					return err
				}
				if text := clean(para.text, false); text != "" {
					*out = append(*out, text)
				}
				*out = append(*out, para.extra...)
				continue
			}
			if isW(t.Name) && t.Name.Local == "tbl" {
				rows, err := p.readTable(depth)
				if err != nil {
					return err
				}
				for _, r := range rows {
					if line := RowText(r); line != "" {
						*out = append(*out, line)
					}
				}
				continue
			}
			level++
		case xml.EndElement:
			level--
		}
	}
	return nil
}

// table reads a table and adds it (builder.docTable).
func (p *docxParser) table(depth int) error {
	rows, err := p.readTable(depth)
	if err != nil {
		return err
	}
	p.tables++
	return p.b.docTable(fmt.Sprintf("table %d", p.tables), rows)
}

// readTable reads the rows of a table; a cell is its paragraphs separated
// by a blank line (a nested table's rows become lines of its cell).
func (p *docxParser) readTable(depth int) ([][]string, error) {
	var rows [][]string
	var row []string
	var cellParas []string
	inCell := false
	for level := 1; level > 0; {
		tok, err := p.d.Token()
		if err != nil {
			return rows, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "Fallback" || isW(t.Name) && (t.Name.Local == "tblPr" || t.Name.Local == "tblGrid" || t.Name.Local == "trPr" || t.Name.Local == "tcPr" || t.Name.Local == "del"):
				err = p.d.Skip()
			case isW(t.Name) && t.Name.Local == "tr":
				row = nil
				level++
			case isW(t.Name) && t.Name.Local == "tc":
				cellParas, inCell = nil, true
				level++
			case isW(t.Name) && t.Name.Local == "p":
				var para docxPara
				if para, err = p.readPara(depth); err == nil && inCell {
					if text := clean(para.text, false); text != "" {
						cellParas = append(cellParas, text)
					}
					cellParas = append(cellParas, para.extra...)
				}
			case isW(t.Name) && t.Name.Local == "tbl":
				if depth >= docxMaxDepth {
					err = p.d.Skip()
					break
				}
				var nested [][]string
				if nested, err = p.readTable(depth + 1); err == nil && inCell {
					for _, r := range nested {
						if line := RowText(r); line != "" {
							cellParas = append(cellParas, line)
						}
					}
				}
			default:
				level++
			}
		case xml.EndElement:
			level--
			switch {
			case isW(t.Name) && t.Name.Local == "tc":
				row = append(row, strings.Join(cellParas, "\n\n"))
				inCell = false
			case isW(t.Name) && t.Name.Local == "tr":
				rows = append(rows, row)
			}
		}
		if err != nil {
			return rows, err
		}
	}
	return rows, nil
}
