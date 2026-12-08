package extract

import (
	"fmt"
	"regexp"
	"strings"
)

// Markdown, as Google Docs exports a document: "#" headings, pipe tables,
// lists, and images inlined as data: URIs (dropped: they are megabytes of
// base64 and no text).
var (
	mdHeadingRe  = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	mdSetext1Re  = regexp.MustCompile(`^ {0,3}=+[ \t]*$`)
	mdSetext2Re  = regexp.MustCompile(`^ {0,3}-+[ \t]*$`)
	mdFenceRe    = regexp.MustCompile("^ {0,3}(```+|~~~+)")
	mdRuleRe     = regexp.MustCompile(`^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$`)
	mdListRe     = regexp.MustCompile(`^[ \t]*([-*+]|\d{1,9}[.)])[ \t]+(.*)$`)
	mdQuoteRe    = regexp.MustCompile(`^ {0,3}>[ \t]?`)
	mdTableSepRe = regexp.MustCompile(`^[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$`)
	mdImageDefRe = regexp.MustCompile(`^[ \t]*\[[^\]]+\]:[ \t]*<?data:`)
	mdImageRe    = regexp.MustCompile(`!\[[^\]]*\](?:\([^)]*\)|\[[^\]]*\])`)
	mdLinkRe     = regexp.MustCompile(`\[([^\]]+)\]\((?:[^()\s]|\([^()\s]*\))*(?:[ \t]+"[^"]*")?\)`)
	mdBoldRe     = regexp.MustCompile(`\*\*([^*\n]+)\*\*|__([^_\n]+)__`)
	mdBreakRe    = regexp.MustCompile(`(?i)<br\s*/?>`)
	mdEscapeRe   = regexp.MustCompile("\\\\([!-/:-@\\[-`{-~])")
)

type mdParser struct {
	b      *builder
	para   []string
	tables int
	err    error
}

// parseMarkdown reads a markdown file: headings, tables, and paragraphs
// (each list item is one).
func parseMarkdown(data []byte, b *builder) error {
	s, err := DecodeText(data)
	if err != nil {
		return err
	}
	lines := strings.Split(lineBreaks.Replace(strings.TrimPrefix(s, "\ufeff")), "\n")
	p := &mdParser{b: b}
	for i := 0; i < len(lines) && p.err == nil; i++ {
		line := lines[i]
		switch {
		case strings.TrimSpace(line) == "":
			p.flush()
		case mdImageDefRe.MatchString(line):
			// An image inlined as data: nothing to read.
		case mdFenceRe.MatchString(line):
			p.flush()
			i = p.code(lines, i)
		case mdHeadingRe.MatchString(line):
			p.flush()
			m := mdHeadingRe.FindStringSubmatch(line)
			p.heading(len(m[1]), m[2])
		case len(p.para) > 0 && mdSetext1Re.MatchString(line):
			p.setext(1)
		case len(p.para) > 0 && mdSetext2Re.MatchString(line) && !mdListRe.MatchString(p.para[len(p.para)-1]):
			p.setext(2)
		case mdTableAt(lines, i):
			p.flush()
			i = p.table(lines, i) - 1
		case mdRuleRe.MatchString(line):
			p.flush()
		case mdListRe.MatchString(line):
			p.flush()
			m := mdListRe.FindStringSubmatch(line)
			marker := m[1]
			if strings.ContainsAny(marker, "-*+") {
				marker = "-"
			}
			p.para = append(p.para, marker+" "+m[2])
		default:
			p.para = append(p.para, mdQuoteRe.ReplaceAllString(line, ""))
		}
	}
	p.flush()
	return settle(p.err, b)
}

// flush writes the pending paragraph.
func (p *mdParser) flush() {
	if len(p.para) > 0 && p.err == nil {
		if text := clean(mdInline(strings.Join(p.para, "\n"), "\n"), false); text != "" {
			p.err = p.b.text(Para, 0, text)
		}
	}
	p.para = p.para[:0]
}

func (p *mdParser) heading(level int, text string) {
	if text = oneLine(mdInline(text, " ")); text != "" {
		p.err = p.b.text(Heading, level, text)
	}
}

// setext turns the pending paragraph into a heading underlined with = or -.
func (p *mdParser) setext(level int) {
	text := strings.Join(p.para, " ")
	p.para = p.para[:0]
	p.heading(level, text)
}

// code reads a fenced block from its opening line and returns the index of
// its closing line (or the last line).
func (p *mdParser) code(lines []string, i int) int {
	fence := strings.TrimSpace(mdFenceRe.FindStringSubmatch(lines[i])[1])
	var body []string
	j := i + 1
	for ; j < len(lines); j++ {
		if t := strings.TrimSpace(lines[j]); strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
			break
		}
		body = append(body, lines[j])
	}
	for _, para := range paragraphs(clean(strings.Join(body, "\n"), true)) {
		if p.err = p.b.text(Para, 0, para); p.err != nil {
			break
		}
	}
	return j
}

// mdTableAt reports a pipe table starting at line i: a row with pipes, then
// a separator row.
func mdTableAt(lines []string, i int) bool {
	return i+1 < len(lines) && strings.Contains(lines[i], "|") && strings.Contains(lines[i+1], "|") &&
		mdTableSepRe.MatchString(lines[i+1])
}

// table reads a pipe table from its header line and returns the index of
// the first line after it.
func (p *mdParser) table(lines []string, i int) int {
	rows := [][]string{mdCells(lines[i])}
	j := i + 2
	for ; j < len(lines); j++ {
		if strings.TrimSpace(lines[j]) == "" || !strings.Contains(lines[j], "|") {
			break
		}
		if len(rows) <= p.b.lim.MaxRows {
			rows = append(rows, mdCells(lines[j]))
		} else {
			p.b.truncated = true
		}
	}
	p.tables++
	p.err = p.b.docTable(fmt.Sprintf("table %d", p.tables), rows)
	return j
}

// mdCells splits a table row on its unescaped pipes.
func mdCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = line[:len(line)-1]
	}
	var cells []string
	var cur strings.Builder
	add := func() {
		cells = append(cells, clean(mdInline(cur.String(), "\n"), false))
		cur.Reset()
	}
	for k := 0; k < len(line); k++ {
		switch {
		case line[k] == '\\' && k+1 < len(line) && line[k+1] == '|':
			cur.WriteByte('|')
			k++
		case line[k] == '|':
			add()
		default:
			cur.WriteByte(line[k])
		}
	}
	add()
	for len(cells) > 0 && cells[len(cells)-1] == "" {
		cells = cells[:len(cells)-1]
	}
	return cells
}

// mdInline removes what only renders: images, link targets, bold markers,
// HTML line breaks (as br) and backslash escapes.
func mdInline(s, br string) string {
	if !strings.ContainsAny(s, "![*_<\\") {
		return s
	}
	s = mdImageRe.ReplaceAllString(s, "")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = mdBoldRe.ReplaceAllString(s, "$1$2")
	s = mdBreakRe.ReplaceAllString(s, br)
	return mdEscapeRe.ReplaceAllString(s, "$1")
}
