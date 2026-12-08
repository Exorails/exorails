package extract

import (
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// PowerPoint: the slides in presentation order (ppt/presentation.xml, else
// the numbers of ppt/slides/slideN.xml), the title placeholder first, then
// the other shapes and tables; speaker notes through each slide's
// relationships. Slide numbers, footers, dates and headers are left out.

var pptxSlideRe = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

func parsePptx(data []byte, b *builder) error {
	z, err := openOOXML(data, b.lim)
	if err != nil {
		return err
	}
	slides := pptxSlides(z)
	for i, name := range slides {
		title, body, err := pptxText(z, name)
		if err != nil {
			return settle(err, b)
		}
		notes := ""
		for _, r := range z.rels(relsOf(name), path.Dir(name)) {
			if strings.HasSuffix(r.typ, "/notesSlide") && r.target != "" {
				_, lines, err := pptxText(z, r.target)
				if err != nil {
					return settle(err, b)
				}
				notes = clean(strings.Join(lines, "\n"), false)
				break
			}
		}
		lines := body
		if title != "" {
			lines = append([]string{title}, body...)
		}
		text := clean(strings.Join(lines, "\n"), false)
		if err := b.slide(text, notes, fmt.Sprintf("slide %d", i+1)); err != nil {
			return settle(err, b)
		}
	}
	return nil
}

// pptxSlides lists the slide parts in presentation order.
func pptxSlides(z *ooxml) []string {
	var out []string
	pres := z.mainPart("ppt/presentation.xml")
	rels := z.rels(relsOf(pres), path.Dir(pres))
	if d, c, err := z.decoder(pres); err == nil {
		func() {
			defer c.Close()
			for {
				tok, err := d.Token()
				if err != nil {
					return
				}
				se, ok := tok.(xml.StartElement)
				if !ok {
					continue
				}
				switch se.Name.Local {
				case "sldId":
					if r, ok := rels[nsAttr(se, "id")]; ok && strings.HasSuffix(r.typ, "/slide") && z.has(r.target) {
						out = append(out, r.target)
					}
				case "notesMasterIdLst", "handoutMasterIdLst", "sldSz", "notesSz", "defaultTextStyle", "extLst":
					_ = d.Skip()
				}
			}
		}()
	}
	if len(out) > 0 {
		return out
	}
	type numbered struct {
		n    int
		name string
	}
	var found []numbered
	for _, name := range z.names("ppt/slides/slide") {
		if m := pptxSlideRe.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(m[1])
			found = append(found, numbered{n, name})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].n < found[j].n })
	for _, f := range found {
		out = append(out, f.name)
	}
	return out
}

// pptxSkip are placeholders that hold no content of their own.
var pptxSkip = map[string]bool{"sldNum": true, "ftr": true, "dt": true, "hdr": true, "sldImg": true}

// pptxShape is one shape or graphic frame being read.
type pptxShape struct {
	ph    string
	isPh  bool
	lines []string
}

// pptxText reads a slide or notes part: the title placeholders' text, and
// every other line (paragraphs of shapes, table rows as "a | b").
func pptxText(z *ooxml, name string) (title string, body []string, err error) {
	d, c, err := z.decoder(name)
	if err == errMissing {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	defer c.Close()
	var titles []string
	var shapes []*pptxShape
	var para strings.Builder
	var cellText []string
	var row []string
	inT, inPara, inCell := false, false, false
	top := func() *pptxShape {
		if len(shapes) == 0 {
			return nil
		}
		return shapes[len(shapes)-1]
	}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Fallback":
				if err := d.Skip(); err != nil {
					return "", nil, err
				}
			case "sp", "graphicFrame":
				shapes = append(shapes, &pptxShape{})
			case "ph":
				if s := top(); s != nil {
					s.isPh = true
					s.ph = attr(t, "type")
				}
			case "p":
				if strings.Contains(t.Name.Space, "drawingml") {
					para.Reset()
					inPara = true
				}
			case "t":
				inT = inPara
			case "br":
				if inPara {
					para.WriteByte('\n')
				}
			case "tr":
				row = nil
			case "tc":
				cellText, inCell = nil, true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "p":
				if inPara && strings.Contains(t.Name.Space, "drawingml") {
					inPara = false
					text := strings.TrimSpace(para.String())
					switch {
					case text == "":
					case inCell:
						cellText = append(cellText, text)
					case top() != nil:
						top().lines = append(top().lines, text)
					default:
						body = append(body, text)
					}
				}
			case "tc":
				row = append(row, oneLine(strings.Join(cellText, " ")))
				inCell = false
			case "tr":
				if line := RowText(row); line != "" && top() != nil {
					top().lines = append(top().lines, line)
				}
			case "sp", "graphicFrame":
				s := top()
				if s == nil {
					break
				}
				shapes = shapes[:len(shapes)-1]
				switch {
				case pptxSkip[s.ph]:
				case s.isPh && (s.ph == "title" || s.ph == "ctrTitle"):
					if text := oneLine(strings.Join(s.lines, " ")); text != "" {
						titles = append(titles, text)
					}
				default:
					body = append(body, s.lines...)
				}
			}
		case xml.CharData:
			if inT {
				para.Write(t)
			}
		}
	}
	return strings.Join(titles, " — "), body, nil
}
