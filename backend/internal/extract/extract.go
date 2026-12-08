// Package extract turns the files of a document source into text parts:
// headings, paragraphs, tables, slides and pages. Office documents are read
// by our own streaming XML readers, PDFs with github.com/ledongthuc/pdf and
// those it cannot read with PDFium (pdfium.go), and every reader is bounded
// (Limits) so that one hostile file cannot exhaust the process. Files are parsed in a child process that can read no
// secret, runs under hard memory and CPU limits and a seccomp filter, and
// dies first when memory runs short (runner.go, child.go).
package extract

import (
	"context"
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

// PartKind says what a part of a document is.
type PartKind uint8

const (
	Heading PartKind = iota + 1
	Para
	Table
	Slide
	Page
)

// Part is one piece of a document, in reading order.
type Part struct {
	Kind     PartKind   `json:"kind"`
	Level    int        `json:"level,omitempty"`    // Heading: 1–6
	Text     string     `json:"text,omitempty"`     // Heading/Para/Slide/Page text
	Locator  string     `json:"locator,omitempty"`  // Slide "slide 3", Page "p. 4", Table sheet name ("Budget") or "table 2"
	Header   []string   `json:"header,omitempty"`   // Table
	Rows     [][]string `json:"rows,omitempty"`     // Table
	RowStart int        `json:"rowStart,omitempty"` // spreadsheet row number of Rows[0]; 0 for a table inside a document
	Notes    string     `json:"notes,omitempty"`    // Slide speaker notes
}

// Doc is the text of one file.
type Doc struct {
	Parts     []Part `json:"parts"`
	Truncated bool   `json:"truncated,omitempty"` // a limit cut the text: the document is partly read
	Chars     int    `json:"chars"`               // runes of text in Parts
	// Approx: a PDF whose fonts the library could not measure (CID fonts),
	// so the order within a line is the file's; PDFium reads it better.
	Approx bool `json:"approx,omitempty"`
}

// Limits bound what one file may cost. A zero field means its default.
type Limits struct {
	MaxBytes      int64 `json:"maxBytes"`      // 25 MiB: a larger input is ErrTooLarge
	MaxChars      int   `json:"maxChars"`      // 1,000,000 runes: beyond, Truncated
	MaxSheets     int   `json:"maxSheets"`     // 30
	MaxRows       int   `json:"maxRows"`       // 5,000 per sheet
	MaxCols       int   `json:"maxCols"`       // 100
	MaxCell       int   `json:"maxCell"`       // 300 runes
	MaxPages      int   `json:"maxPages"`      // 1,000
	MaxZipBytes   int64 `json:"maxZipBytes"`   // 100 MiB decompressed, all entries together
	MaxZipEntries int   `json:"maxZipEntries"` // 5,000
}

// DefaultLimits are the default bounds of an extraction; a caller narrows
// them (the gateway's live reads take 10 MiB at most).
func DefaultLimits() Limits {
	return Limits{
		MaxBytes:      25 << 20,
		MaxChars:      1_000_000,
		MaxSheets:     30,
		MaxRows:       5000,
		MaxCols:       100,
		MaxCell:       300,
		MaxPages:      1000,
		MaxZipBytes:   100 << 20,
		MaxZipEntries: 5000,
	}
}

// orDefault fills the zero fields: Limits{MaxBytes: 10 << 20} bounds the
// input and keeps every other default, never "no limit".
func (l Limits) orDefault() Limits {
	d := DefaultLimits()
	if l.MaxBytes <= 0 {
		l.MaxBytes = d.MaxBytes
	}
	if l.MaxChars <= 0 {
		l.MaxChars = d.MaxChars
	}
	if l.MaxSheets <= 0 {
		l.MaxSheets = d.MaxSheets
	}
	if l.MaxRows <= 0 {
		l.MaxRows = d.MaxRows
	}
	if l.MaxCols <= 0 {
		l.MaxCols = d.MaxCols
	}
	if l.MaxCell <= 0 {
		l.MaxCell = d.MaxCell
	}
	if l.MaxPages <= 0 {
		l.MaxPages = d.MaxPages
	}
	if l.MaxZipBytes <= 0 {
		l.MaxZipBytes = d.MaxZipBytes
	}
	if l.MaxZipEntries <= 0 {
		l.MaxZipEntries = d.MaxZipEntries
	}
	return l
}

// The outcomes a caller tells apart (a live read says why a file cannot be
// shown). None of them carries text from the file.
var (
	ErrUnsupported = errors.New("extract: unsupported file type")
	ErrNoText      = errors.New("extract: no text in the file")
	ErrEncrypted   = errors.New("extract: the file is encrypted")
	ErrTooLarge    = errors.New("extract: the file is too large")
	ErrCorrupt     = errors.New("extract: the file cannot be read")
	ErrTimeout     = errors.New("extract: reading the file took too long")
	// ErrKilled: the extraction child was killed by a signal the runner
	// did not send, other than its CPU limit (ErrTimeout): above all the
	// kernel's OOM killer, which picks the children first (oom_score_adj
	// 1000) when the host or the container runs short of memory, whoever
	// used it. The child's own memory limit is ErrTooLarge instead (the Go
	// runtime fails at it and says so). Not the file's own failure: it may
	// be read again later.
	ErrKilled = errors.New("extract: reading the file was stopped by the system")
)

// KindOf names the extract kind of a file from its MIME type, then its
// extension: docx | pptx | xlsx | pdf | markdown | html | csv | tsv | text,
// or "" when the file is not one we read. Google-native files are exported
// by their connector, which sets the kind of the export.
func KindOf(mime, name string) string {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	switch mime {
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.template",
		"application/vnd.ms-word.document.macroenabled.12",
		"application/vnd.ms-word.template.macroenabled.12":
		return "docx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		"application/vnd.openxmlformats-officedocument.presentationml.slideshow",
		"application/vnd.openxmlformats-officedocument.presentationml.template",
		"application/vnd.ms-powerpoint.presentation.macroenabled.12",
		"application/vnd.ms-powerpoint.slideshow.macroenabled.12":
		return "pptx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.template",
		"application/vnd.ms-excel.sheet.macroenabled.12",
		"application/vnd.ms-excel.template.macroenabled.12":
		return "xlsx"
	case "application/pdf", "application/x-pdf":
		return "pdf"
	case "text/markdown", "text/x-markdown":
		return "markdown"
	case "text/html", "application/xhtml+xml":
		return "html"
	case "text/csv", "application/csv":
		return "csv"
	case "text/tab-separated-values":
		return "tsv"
	case "text/plain", "application/json", "application/ld+json", "text/json", "application/xml", "text/xml",
		"application/yaml", "application/x-yaml", "text/yaml", "text/x-yaml":
		return "text"
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".docx", ".docm", ".dotx", ".dotm":
		return "docx"
	case ".pptx", ".pptm", ".ppsx", ".ppsm", ".potx", ".potm":
		return "pptx"
	case ".xlsx", ".xlsm", ".xltx", ".xltm":
		return "xlsx"
	case ".pdf":
		return "pdf"
	case ".md", ".markdown":
		return "markdown"
	case ".html", ".htm", ".xhtml":
		return "html"
	case ".csv":
		return "csv"
	case ".tsv", ".tab":
		return "tsv"
	case ".txt", ".text", ".json", ".xml", ".yaml", ".yml", ".log":
		return "text"
	}
	return ""
}

// Supported reports whether a kind is read: every extract kind, and the
// Google-native kinds (gdoc, gsheet, gslides), which are read through their
// export (markdown, xlsx, pptx).
func Supported(kind string) bool {
	switch kind {
	case "docx", "pptx", "xlsx", "pdf", "markdown", "html", "csv", "tsv", "text", "gdoc", "gsheet", "gslides":
		return true
	}
	return false
}

// Binary reports the zipped Office formats and PDF: the kinds parsed in
// the child process whenever a runner is set (the text kinds too when the
// runner says Text), and that cannot be read from a cut download.
func Binary(kind string) bool {
	switch kind {
	case "docx", "pptx", "xlsx", "pdf":
		return true
	}
	return false
}

// Parse extracts the text of data in this process. It is pure, bounded by
// lim (zero fields: defaults), and turns a panic of a reader into
// ErrCorrupt. A file that yields no text at all is ErrNoText.
func Parse(kind string, data []byte, lim Limits) (doc *Doc, err error) {
	lim = lim.orDefault()
	defer func() {
		if r := recover(); r != nil {
			doc, err = nil, panicCause(r)
		}
	}()
	if int64(len(data)) > lim.MaxBytes {
		return nil, ErrTooLarge
	}
	b := newBuilder(lim)
	switch kind {
	case "docx":
		err = parseDocx(data, b)
	case "pptx":
		err = parsePptx(data, b)
	case "xlsx":
		err = parseXlsx(data, b)
	case "pdf":
		err = parsePDF(data, b)
	case "markdown":
		err = parseMarkdown(data, b)
	case "html":
		err = parseHTML(data, b)
	case "csv":
		err = parseCSV(data, b)
	case "tsv":
		err = parseTSV(data, b)
	case "text":
		err = parseText(data, b)
	default:
		return nil, ErrUnsupported
	}
	if err != nil {
		if Cause(err) != "" {
			return nil, corrupt(err) // a reader's own error: unreadable, and why
		}
		return nil, err
	}
	doc = b.doc()
	if doc.Chars == 0 {
		return nil, ErrNoText
	}
	return doc, nil
}

// Extract extracts the text of data in a child process through Default()
// when a runner is set: the binary kinds always, the text kinds too when
// the runner says Text. Everything else (and everything when no runner is
// set, as in tests) is parsed in this process with the runner's limits.
func Extract(ctx context.Context, kind string, data []byte) (*Doc, error) {
	if !Supported(kind) {
		return nil, ErrUnsupported
	}
	r := Default()
	if r != nil && (Binary(kind) || r.Text) {
		return r.Run(ctx, kind, data)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	lim := DefaultLimits()
	if r != nil {
		lim = r.Limits
	}
	return Parse(kind, data, lim)
}

// Text renders a document as plain text for a live read: headings as
// markdown headings, tables as "a | b | c" lines, slides and pages under a
// "--- slide 3 ---" or "--- p. 4 ---" line.
func (d *Doc) Text() string {
	if d == nil {
		return ""
	}
	var b strings.Builder
	sep := func() {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
	}
	for _, p := range d.Parts {
		switch p.Kind {
		case Heading:
			sep()
			b.WriteString(strings.Repeat("#", min(max(p.Level, 1), 6)) + " " + p.Text)
		case Para:
			sep()
			b.WriteString(p.Text)
		case Table:
			sep()
			var lines []string
			if p.RowStart > 0 && p.Locator != "" {
				lines = append(lines, "Sheet: "+p.Locator)
			}
			if len(p.Header) > 0 {
				lines = append(lines, RowText(p.Header))
			}
			for _, r := range p.Rows {
				if l := RowText(r); l != "" {
					lines = append(lines, l)
				}
			}
			b.WriteString(strings.Join(lines, "\n"))
		case Slide, Page:
			sep()
			b.WriteString("--- " + p.Locator + " ---\n" + p.Text)
			if p.Notes != "" {
				b.WriteString("\nNotes: " + p.Notes)
			}
		}
	}
	return b.String()
}

// RowText renders a table row as "a | b | c", trailing empty cells left
// out; "" for a row with nothing in it.
func RowText(cells []string) string {
	n := len(cells)
	for n > 0 && strings.TrimSpace(cells[n-1]) == "" {
		n--
	}
	return strings.Join(cells[:n], " | ")
}

// runeCount is utf8.RuneCountInString, named for the reader.
func runeCount(s string) int { return utf8.RuneCountInString(s) }
