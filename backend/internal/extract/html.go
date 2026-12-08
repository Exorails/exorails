package extract

import (
	"html"
	"regexp"
	"strings"
)

var (
	htmlDropRe  = regexp.MustCompile(`(?is)<(script|style|head)[^>]*>.*?</(script|style|head)>|<!--.*?-->`)
	htmlTagRe   = regexp.MustCompile(`(?s)<[^>]+>`)
	htmlBlockRe = regexp.MustCompile(`(?i)^</?(p|div|br|tr|li|h[1-6]|table|section|article|header|footer|ul|ol|blockquote|pre|hr|title)\b`)
	htmlCellRe  = regexp.MustCompile(`(?i)^</?(td|th)\b`)
	htmlSpaceRe = regexp.MustCompile(`[ \t\x{00a0}]+`)
	htmlLinesRe = regexp.MustCompile(`\n{3,}`)
)

// HTMLToText strips markup: block elements break lines, cells separate
// with a space, inline tags vanish, scripts, styles and comments go. It is
// the connectors' reader of HTML mail bodies, moved here unchanged.
func HTMLToText(s string) string {
	s = htmlDropRe.ReplaceAllString(s, "")
	s = htmlTagRe.ReplaceAllStringFunc(s, func(m string) string {
		switch {
		case htmlBlockRe.MatchString(m):
			return "\n"
		case htmlCellRe.MatchString(m):
			return " "
		}
		return ""
	})
	s = html.UnescapeString(s)
	s = htmlSpaceRe.ReplaceAllString(s, " ")
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		b.WriteString(strings.TrimSpace(line))
		b.WriteByte('\n')
	}
	return strings.TrimSpace(htmlLinesRe.ReplaceAllString(b.String(), "\n\n"))
}
