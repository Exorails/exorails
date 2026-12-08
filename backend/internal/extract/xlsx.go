package extract

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

// Excel workbooks: the sheets in workbook order (hidden ones included,
// "veryHidden" ones left out), each streamed row by row. Shared strings,
// inline strings, booleans, errors and numbers are rendered as Excel shows
// them where it matters: dates by their number format (1900 and 1904
// systems), percentages.

type xlsxSheetRef struct {
	name, part string
}

type xlsxBook struct {
	sheets   []xlsxSheetRef
	date1904 bool
	strings  []string
	formats  []xlsxFormat // by cell style index (cellXfs)
}

// xlsxFormat is what a cell style says about rendering a number.
type xlsxFormat uint8

const (
	xlsxNumber xlsxFormat = iota
	xlsxDate
	xlsxPercent
)

func parseXlsx(data []byte, b *builder) error {
	z, err := openOOXML(data, b.lim)
	if err != nil {
		return err
	}
	book, err := readXlsxBook(z, b.lim)
	if err != nil {
		return settle(err, b)
	}
	read := 0
	for _, sh := range book.sheets {
		if read >= b.lim.MaxSheets {
			b.truncated = true
			break
		}
		read++
		if err := readXlsxSheet(z, book, sh, b); err != nil {
			return settle(err, b)
		}
	}
	return nil
}

// readXlsxBook reads the workbook: sheets, date system, shared strings and
// number formats.
func readXlsxBook(z *ooxml, lim Limits) (*xlsxBook, error) {
	book := &xlsxBook{}
	wb := z.mainPart("xl/workbook.xml")
	rels := z.rels(relsOf(wb), path.Dir(wb))
	d, c, err := z.decoder(wb)
	if err == errMissing {
		return nil, &corruptError{cause: "no workbook part"}
	}
	if err != nil {
		return nil, err
	}
	defer c.Close()
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "workbookPr":
			v := strings.ToLower(attr(se, "date1904"))
			book.date1904 = v == "1" || v == "true"
		case "sheet":
			if attr(se, "state") == "veryHidden" {
				continue
			}
			r, ok := rels[nsAttr(se, "id")]
			if !ok || !strings.HasSuffix(r.typ, "/worksheet") || !z.has(r.target) {
				continue // a chart sheet, a dialog or macro sheet: no cells
			}
			book.sheets = append(book.sheets, xlsxSheetRef{name: oneLine(attr(se, "name")), part: r.target})
		case "definedNames", "extLst", "bookViews", "calcPr":
			if err := d.Skip(); err != nil {
				return nil, err
			}
		}
	}
	strs, err := readXlsxStrings(z, z.related(wb, "/sharedStrings", "xl/sharedStrings.xml"), lim)
	if err != nil {
		return nil, err
	}
	book.strings = strs
	book.formats = readXlsxFormats(z, z.related(wb, "/styles", "xl/styles.xml"))
	return book, nil
}

// readXlsxStrings reads the shared strings, each bounded to the cell size
// (a cell never shows more).
func readXlsxStrings(z *ooxml, part string, lim Limits) ([]string, error) {
	d, c, err := z.decoder(part)
	if err == errMissing {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var out []string
	var sb strings.Builder
	inT := false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				sb.Reset()
			case "t":
				inT = true
			case "rPh", "phoneticPr":
				if err := d.Skip(); err != nil {
					return nil, err
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inT = false
			case "si":
				s := sb.String()
				if len(s) > 4*(lim.MaxCell+1) {
					s = cutRunes(s, lim.MaxCell+1)
				}
				out = append(out, s)
			}
		case xml.CharData:
			if inT {
				sb.Write(t)
			}
		}
	}
}

// readXlsxFormats reads what each cell style does to a number: a date, a
// percentage, or nothing.
func readXlsxFormats(z *ooxml, part string) []xlsxFormat {
	d, c, err := z.decoder(part)
	if err != nil {
		return nil
	}
	defer c.Close()
	custom := map[int]string{}
	var out []xlsxFormat
	inXfs := false
	for {
		tok, err := d.Token()
		if err != nil {
			return out
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				if id, err := strconv.Atoi(attr(t, "numFmtId")); err == nil {
					custom[id] = attr(t, "formatCode")
				}
			case "cellXfs":
				inXfs = true
			case "xf":
				if inXfs {
					id, _ := strconv.Atoi(attr(t, "numFmtId"))
					out = append(out, xlsxFormatOf(id, custom))
				}
			case "fonts", "fills", "borders", "cellStyles", "dxfs", "extLst", "colors", "tableStyles":
				_ = d.Skip()
			}
		case xml.EndElement:
			if t.Name.Local == "cellXfs" {
				inXfs = false
			}
		}
	}
}

// xlsxFormatOf classifies a number format: the built-in date and time
// formats (14–22, 45–47, and the East Asian 27–36 and 50–58), percentages
// (9, 10), and custom codes by the letters they use outside quotes,
// escapes and brackets.
func xlsxFormatOf(id int, custom map[int]string) xlsxFormat {
	switch {
	case id >= 14 && id <= 22, id >= 45 && id <= 47, id >= 27 && id <= 36, id >= 50 && id <= 58:
		return xlsxDate
	case id == 9 || id == 10:
		return xlsxPercent
	}
	code, ok := custom[id]
	if !ok {
		return xlsxNumber
	}
	if i := strings.IndexByte(code, ';'); i >= 0 {
		code = code[:i] // the positive section decides
	}
	var plain strings.Builder
	for i := 0; i < len(code); i++ {
		switch c := code[i]; c {
		case '"':
			for i++; i < len(code) && code[i] != '"'; i++ {
			}
		case '\\', '_', '*':
			i++
		case '[':
			j := strings.IndexByte(code[i:], ']')
			if j < 0 {
				i = len(code)
				break
			}
			if inner := strings.ToLower(code[i+1 : i+j]); inner == "h" || inner == "hh" || inner == "m" || inner == "mm" || inner == "s" || inner == "ss" {
				plain.WriteString(inner) // elapsed time
			}
			i += j
		default:
			plain.WriteByte(c)
		}
	}
	p := strings.ToLower(plain.String())
	switch {
	case strings.ContainsAny(p, "dmy") || strings.Contains(p, "h") && strings.Contains(p, ":"):
		return xlsxDate
	case strings.Contains(p, "%"):
		return xlsxPercent
	}
	return xlsxNumber
}

// readXlsxSheet streams one worksheet into Table parts.
func readXlsxSheet(z *ooxml, book *xlsxBook, ref xlsxSheetRef, b *builder) error {
	d, c, err := z.decoder(ref.part)
	if err != nil {
		if err == errMissing {
			return nil
		}
		return err
	}
	defer c.Close()
	acc := newSheet(b, ref.name, true)
	lim := b.lim
	var cells []string
	rowNum, col := 0, 0
	strs := true
	// the cell being read
	var typ, value, inline string
	style := -1
	inV, inIs, inT := false, false, false
	inRow := false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			acc.flush()
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				inRow = true
				if n, err := strconv.Atoi(attr(t, "r")); err == nil && n > rowNum {
					rowNum = n
				} else {
					rowNum++
				}
				cells, col, strs = cells[:0], 0, true
			case "c":
				typ, value, inline, style = attr(t, "t"), "", "", -1
				if s, err := strconv.Atoi(attr(t, "s")); err == nil {
					style = s
				}
				if ci := xlsxColumn(attr(t, "r")); ci >= 0 {
					col = ci
				}
			case "v":
				inV = true
			case "is":
				inIs = true
			case "t":
				inT = inIs
			case "f", "rPh", "extLst":
				if err := d.Skip(); err != nil {
					acc.flush()
					return err
				}
			case "sheetPr", "dimension", "sheetViews", "sheetFormatPr", "cols", "mergeCells", "conditionalFormatting",
				"dataValidations", "hyperlinks", "pageMargins", "pageSetup", "headerFooter", "drawing", "legacyDrawing", "tableParts":
				if err := d.Skip(); err != nil {
					acc.flush()
					return err
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "is":
				inIs = false
			case "c":
				if col < lim.MaxCols {
					text, isStr := book.render(typ, value, inline, style)
					for len(cells) < col {
						cells = append(cells, "")
					}
					if text != "" {
						cells = append(cells, text)
						strs = strs && isStr
					} else {
						cells = append(cells, "")
					}
				} else if value != "" || inline != "" {
					acc.truncated = true
				}
				col++
			case "row":
				inRow = false
				if !acc.row(rowNum, cells, strs) {
					return acc.flush()
				}
			case "sheetData":
				return acc.flush()
			}
		case xml.CharData:
			switch {
			case inV && inRow:
				value += string(t)
			case inT && inRow:
				inline += string(t)
			}
		}
	}
	return acc.flush()
}

// xlsxColumn is the 0-based column of a cell reference ("C5" → 2), or -1.
func xlsxColumn(ref string) int {
	n := 0
	i := 0
	for ; i < len(ref); i++ {
		c := ref[i] | 0x20
		if c < 'a' || c > 'z' {
			break
		}
		n = n*26 + int(c-'a'+1)
		if n > 1<<20 {
			return -1
		}
	}
	if i == 0 {
		return -1
	}
	return n - 1
}

// render gives a cell's text and whether it is a string cell.
func (book *xlsxBook) render(typ, value, inline string, style int) (string, bool) {
	switch typ {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || i < 0 || i >= len(book.strings) {
			return "", true
		}
		return book.strings[i], true
	case "str":
		return value, true
	case "inlineStr":
		return inline, true
	case "b":
		if strings.TrimSpace(value) == "1" {
			return "TRUE", false
		}
		return "FALSE", false
	case "e":
		return value, false
	case "d":
		if t, err := time.Parse(time.RFC3339, value); err == nil {
			return xlsxTime(t, true), false
		}
		if t, err := time.Parse("2006-01-02T15:04:05", value); err == nil {
			return xlsxTime(t, true), false
		}
		if t, err := time.Parse("2006-01-02", value); err == nil {
			return t.Format("2006-01-02"), false
		}
		return value, false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	f, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return value, false
	}
	format := xlsxNumber
	if style >= 0 && style < len(book.formats) {
		format = book.formats[style]
	}
	switch format {
	case xlsxDate:
		if s, ok := excelDate(f, book.date1904); ok {
			return s, false
		}
	case xlsxPercent:
		return formatNumber(f*100) + "%", false
	}
	return formatNumber(f), false
}

// formatNumber prints a number the way a person reads it: integers whole,
// others with at most 15 significant digits (0.1+0.2 reads 0.3).
func formatNumber(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', 15, 64)
}

// excelDate renders a date serial: "2006-01-02", with " 15:04" when it has
// a time of day, or only "15:04" for a time (a serial below 1). In the 1900
// system serial 1 is 1900-01-01 and 60 the fictitious 1900-02-29 that Excel
// inherited from Lotus; in the 1904 system serial 0 is 1904-01-01.
func excelDate(serial float64, date1904 bool) (string, bool) {
	if serial < 0 || serial > 2958465 {
		return "", false
	}
	days := math.Floor(serial)
	secs := math.Round((serial - days) * 86400)
	if secs >= 86400 {
		days++
		secs -= 86400
	}
	clock := time.Duration(secs) * time.Second
	if days == 0 && !date1904 || serial < 1 && date1904 {
		return xlsxClock(clock), true
	}
	var t time.Time
	switch {
	case date1904:
		t = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days))
	case days >= 61:
		t = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days))
	case days == 60:
		t = time.Date(1900, 2, 28, 0, 0, 0, 0, time.UTC)
	default:
		t = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(days))
	}
	return xlsxTime(t.Add(clock), false), true
}

// xlsxTime prints a moment: the date, and the time of day when there is one.
func xlsxTime(t time.Time, keepZone bool) string {
	if !keepZone {
		t = t.UTC()
	}
	clock := time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second
	if clock == 0 {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02") + " " + xlsxClock(clock)
}

func xlsxClock(d time.Duration) string {
	h, m, s := int(d/time.Hour), int(d/time.Minute)%60, int(d/time.Second)%60
	if s != 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", h, m)
}
