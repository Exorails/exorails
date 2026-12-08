package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Exorails/exorails/backend/internal/model"
)

// Google Sheets writes, offered when read-only is off: cells, rows, tabs
// and new spreadsheets. Every cell goes through the formula guard
// (formulaguard.go) and every input is bounded before anything is
// written.

// Bounds of one call. 50,000 characters is Google's own limit for a cell.
const (
	sheetsMaxRows  = 1000    // rows written, inserted or deleted
	sheetsMaxCols  = 200     // cells in one row
	sheetsMaxCells = 10000   // cells written
	sheetsMaxCell  = 50000   // characters in one cell
	sheetsMaxText  = 2 << 20 // bytes of text written
	sheetsMaxTabs  = 200     // a spreadsheet with this many tabs gets no more
	sheetsMaxName  = 100     // characters in a tab name
	sheetsMaxTitle = 200     // characters in a spreadsheet title
	sheetsMaxRange = 500     // characters in a range
)

// The grid Google gives a new tab: 1,000 rows of 26 columns (A to Z).
const (
	sheetsGridRows = 1000
	sheetsGridCols = 26
)

// sheetsWrites are the tools that change a spreadsheet.
var sheetsWrites = []string{"update_range", "append_rows", "add_sheet", "insert_rows", "clear_range", "delete_rows", "create_spreadsheet"}

// The arguments the Sheets tools share.
const (
	sheetsIDProp  = `"spreadsheet":{"type":"string","description":"the spreadsheet id, which is also its Google Drive file id, or its Google Sheets link"}`
	sheetsTabProp = `"sheet":{"type":"string","description":"tab name"}`
	sheetsRows    = `{"type":"array","description":"rows, each a list of cells: text, a number, true or false, or null to leave a cell as it is","items":{"type":"array","items":{}}}`
	// sheetsTyped says how cells are entered, the formula guard and the bounds.
	sheetsTyped = "Cells are entered as if typed in Google Sheets: numbers, dates and formulas such as =SUM(B2:B9) are recognized, but a formula calling IMPORTXML, IMPORTHTML, IMPORTDATA, IMPORTFEED, IMPORTRANGE, IMAGE, HYPERLINK or WEBSERVICE is written as text. At most 1,000 rows, 200 cells per row and 10,000 cells."
)

// sheetsWriteTools are the write tools; read-only hints false, destructive
// for those that erase or overwrite.
func sheetsWriteTools() []model.ToolSnapshot {
	return []model.ToolSnapshot{
		tool("update_range", "Write cells", "Replace the values of a range in A1 notation (like Q1!B2:D4, or a tab name to start at its A1; quote a tab named like a cell: 'Q1') with rows of cells. "+sheetsTyped,
			`{"type":"object","properties":{`+sheetsIDProp+`,"range":{"type":"string"},"rows":`+sheetsRows+`},"required":["spreadsheet","range","rows"]}`, false, true),
		tool("append_rows", "Append rows", "Add rows of cells after the last row of a tab's table. "+sheetsTyped,
			`{"type":"object","properties":{`+sheetsIDProp+`,`+sheetsTabProp+`,"rows":`+sheetsRows+`},"required":["spreadsheet","sheet","rows"]}`, false, false),
		tool("add_sheet", "Add a tab", "Add a tab to a spreadsheet, with an optional header row written in its first row (entered as in update_range).",
			`{"type":"object","properties":{`+sheetsIDProp+`,"sheet":{"type":"string","description":"name of the new tab"},"header":{"type":"array","description":"the header row: a list of cells","items":{}}},"required":["spreadsheet","sheet"]}`, false, false),
		tool("insert_rows", "Insert rows", "Insert rows in a tab before row before_row (1-based): that row and the ones below move down. Pass rows to fill the new rows, or count for empty ones (default 1). To add rows at the end, use append_rows. "+sheetsTyped,
			`{"type":"object","properties":{`+sheetsIDProp+`,`+sheetsTabProp+`,"before_row":{"type":"integer","minimum":1,"description":"1-based row the first new row takes"},"count":{"type":"integer","minimum":1,"description":"number of empty rows, when rows is not given"},"rows":`+sheetsRows+`},"required":["spreadsheet","sheet","before_row"]}`, false, false),
		tool("clear_range", "Clear cells", "Erase the values of a range in A1 notation (like Q1!A2:F50, or a tab name for the whole tab; quote a tab named like a cell: 'Q1'). Formatting is kept.",
			`{"type":"object","properties":{`+sheetsIDProp+`,"range":{"type":"string"}},"required":["spreadsheet","range"]}`, false, true),
		tool("delete_rows", "Delete rows", "Delete the rows first_row to last_row (1-based, inclusive; last_row defaults to first_row) of a tab: the rows below move up. At most 1,000 rows; a tab keeps at least one row.",
			`{"type":"object","properties":{`+sheetsIDProp+`,`+sheetsTabProp+`,"first_row":{"type":"integer","minimum":1},"last_row":{"type":"integer","minimum":1}},"required":["spreadsheet","sheet","first_row"]}`, false, true),
		tool("create_spreadsheet", "Create a spreadsheet", "Create a spreadsheet in the Google Drive of the authorized account, with an optional name for its first tab and rows to write in it. Returns its id, which is also its Drive file id, and its link. "+sheetsTyped,
			`{"type":"object","properties":{"title":{"type":"string"},"sheet":{"type":"string","description":"name of the first tab"},"rows":`+sheetsRows+`},"required":["title"]}`, false, false),
	}
}

// write runs a write tool.
func (s *gsheetsSession) write(ctx context.Context, name string, a args) *Result {
	if name == "create_spreadsheet" {
		return s.createSpreadsheet(ctx, a)
	}
	id, err := spreadsheetID(a)
	if err != nil {
		return errResult("%v", err)
	}
	switch name {
	case "update_range":
		return s.updateRange(ctx, id, a)
	case "append_rows":
		return s.appendRows(ctx, id, a)
	case "add_sheet":
		return s.addSheet(ctx, id, a)
	case "insert_rows":
		return s.insertRows(ctx, id, a)
	case "clear_range":
		return s.clearRange(ctx, id, a)
	}
	return s.deleteRows(ctx, id, a)
}

func (s *gsheetsSession) updateRange(ctx context.Context, id string, a args) *Result {
	rng, err := rangeArg(a)
	if err != nil {
		return errResult("%v", err)
	}
	rows, err := sheetRows(a, "rows")
	if err != nil {
		return errResult("%v", err)
	}
	if len(rows) == 0 {
		return errResult("rows is required: a list of rows, each a list of cells")
	}
	m, err := s.meta(ctx, id)
	if err != nil {
		return errResult("%v", err)
	}
	rng, bad := m.resolve(rng)
	if bad != nil {
		return bad
	}
	added := ""
	if t, col, row, ok := m.target(rng); ok {
		if added, err = s.grow(ctx, id, t, col, row, rows); err != nil {
			return errResult("%v", err)
		}
	}
	where, cells, guarded, err := s.putRows(ctx, id, rng, rows)
	if err != nil {
		return errResult("%v", err)
	}
	done := fmt.Sprintf("Updated %s in %s of the spreadsheet %q", plural(cells, "cell", "cells"), where, m.Title)
	if added != "" {
		done += "; the tab grew by " + added + " to hold them"
	}
	return sheetsResult(done+".", m.link(m.tabOf(where)), guardNote(guarded, where))
}

func (s *gsheetsSession) appendRows(ctx context.Context, id string, a args) *Result {
	sheet := tabArg(a)
	if sheet == "" {
		return errResult("sheet is required: the name of the tab")
	}
	rows, err := sheetRows(a, "rows")
	if err != nil {
		return errResult("%v", err)
	}
	if len(rows) == 0 {
		return errResult("rows is required: a list of rows, each a list of cells")
	}
	m, err := s.meta(ctx, id)
	if err != nil {
		return errResult("%v", err)
	}
	t := m.tab(sheet)
	if t == nil {
		return m.noTab(sheet)
	}
	values, guarded := guardRows(rows)
	b, _ := json.Marshal(map[string]any{"majorDimension": "ROWS", "values": values})
	var out struct {
		Updates struct {
			UpdatedRange string `json:"updatedRange"`
			UpdatedRows  int    `json:"updatedRows"`
			UpdatedCells int    `json:"updatedCells"`
		} `json:"updates"`
	}
	q := url.Values{"valueInputOption": {"USER_ENTERED"}, "insertDataOption": {"INSERT_ROWS"}}
	if err := s.send(ctx, http.MethodPost, "/v4/spreadsheets/"+pathID(id)+"/values/"+url.PathEscape(quoteTab(t.Title))+":append", q, b, &out); err != nil {
		return errResult("%v", err)
	}
	u := out.Updates
	if u.UpdatedRows == 0 {
		u.UpdatedRows = len(rows)
	}
	if u.UpdatedCells == 0 {
		u.UpdatedCells = countCells(rows)
	}
	done := fmt.Sprintf("Appended %s (%s) to the tab %q of the spreadsheet %q", plural(u.UpdatedRows, "row", "rows"), plural(u.UpdatedCells, "cell", "cells"), t.Title, m.Title)
	if u.UpdatedRange != "" {
		done += ", at " + u.UpdatedRange
	}
	return sheetsResult(done+".", m.link(t), guardNote(guarded, u.UpdatedRange))
}

func (s *gsheetsSession) addSheet(ctx context.Context, id string, a args) *Result {
	name := tabArg(a)
	if err := checkName("sheet", name, sheetsMaxName); err != nil {
		return errResult("%v", err)
	}
	header, err := headerArg(a)
	if err != nil {
		return errResult("%v", err)
	}
	m, err := s.meta(ctx, id)
	if err != nil {
		return errResult("%v", err)
	}
	if t := m.tab(name); t != nil {
		return errResult("the spreadsheet %q already has a tab named %q", m.Title, t.Title)
	}
	if len(m.Tabs) >= sheetsMaxTabs {
		return errResult("the spreadsheet %q already has %d tabs; no more are added here", m.Title, len(m.Tabs))
	}
	props := map[string]any{"title": name}
	if g := newGrid(header); g != nil {
		props["gridProperties"] = g
	}
	b, _ := json.Marshal(map[string]any{"requests": []any{map[string]any{"addSheet": map[string]any{"properties": props}}}})
	var out struct {
		Replies []struct {
			AddSheet struct {
				Properties struct {
					SheetID *int64 `json:"sheetId"`
					Title   string `json:"title"`
				} `json:"properties"`
			} `json:"addSheet"`
		} `json:"replies"`
	}
	if err := s.send(ctx, http.MethodPost, "/v4/spreadsheets/"+pathID(id)+":batchUpdate", nil, b, &out); err != nil {
		return errResult("%v", err)
	}
	t := &sheetTab{Title: name}
	if len(out.Replies) > 0 {
		p := out.Replies[0].AddSheet.Properties
		t.ID = p.SheetID
		if p.Title != "" {
			t.Title = p.Title
		}
	}
	done := fmt.Sprintf("Added the tab %q to the spreadsheet %q", t.Title, m.Title)
	if header == nil {
		return sheetsResult(done+".", m.link(t), "")
	}
	where, cells, guarded, err := s.putRows(ctx, id, fillRange(t.Title, 1, header), header)
	if err != nil {
		return sheetsResult(done+fmt.Sprintf(", but its header row could not be written: %v.", err), m.link(t), "")
	}
	return sheetsResult(done+fmt.Sprintf(", with a header row of %s at %s.", plural(cells, "cell", "cells"), where), m.link(t), guardNote(guarded, where))
}

func (s *gsheetsSession) insertRows(ctx context.Context, id string, a args) *Result {
	sheet := tabArg(a)
	if sheet == "" {
		return errResult("sheet is required: the name of the tab")
	}
	before, err := rowArg(a, "before_row")
	if err != nil {
		return errResult("%v", err)
	}
	if before == 0 {
		return errResult("before_row is required: the 1-based row the first new row takes")
	}
	count, err := rowArg(a, "count")
	if err != nil {
		return errResult("%v", err)
	}
	rows, err := sheetRows(a, "rows")
	if err != nil {
		return errResult("%v", err)
	}
	if len(rows) > 0 {
		if count != 0 && count != len(rows) {
			return errResult("count (%d) and rows (%d) disagree; give rows alone to insert filled rows", count, len(rows))
		}
		count = len(rows)
	}
	if count == 0 {
		count = 1
	}
	if count > sheetsMaxRows {
		return errResult("at most %d rows can be inserted at once", sheetsMaxRows)
	}
	m, err := s.meta(ctx, id)
	if err != nil {
		return errResult("%v", err)
	}
	t, bad := m.gridTab(sheet)
	if bad != nil {
		return bad
	}
	if before > t.Rows {
		return errResult("the tab %q has %s; before_row must be from 1 to %d (append_rows adds rows at the end)", t.Title, plural(t.Rows, "row", "rows"), t.Rows)
	}
	reqs := []any{map[string]any{"insertDimension": map[string]any{
		"range":             map[string]any{"sheetId": *t.ID, "dimension": "ROWS", "startIndex": before - 1, "endIndex": before - 1 + count},
		"inheritFromBefore": before > 1, // the first row has none before it
	}}}
	// The new rows hold the cells; columns may be missing.
	grow, added := growth(t, 0, rowsWidth(rows))
	if len(rows) > 0 {
		reqs = append(reqs, grow...)
	}
	if err := s.batch(ctx, id, reqs...); err != nil {
		return errResult("%v", err)
	}
	span := fmt.Sprintf("row %d is new", before)
	if count > 1 {
		span = fmt.Sprintf("rows %d to %d are new", before, before+count-1)
	}
	done := fmt.Sprintf("Inserted %s before row %d of the tab %q in the spreadsheet %q: %s, the rows below moved down", plural(count, "row", "rows"), before, t.Title, m.Title, span)
	if len(rows) == 0 {
		return sheetsResult(done+".", m.link(t), "")
	}
	if added != "" {
		done += "; the tab grew by " + added
	}
	where, cells, guarded, err := s.putRows(ctx, id, fillRange(t.Title, before, rows), rows)
	if err != nil {
		return sheetsResult(done+fmt.Sprintf("; but the cells could not be written, so the new rows are empty: %v.", err), m.link(t), "")
	}
	return sheetsResult(done+fmt.Sprintf("; wrote %s in %s.", plural(cells, "cell", "cells"), where), m.link(t), guardNote(guarded, where))
}

func (s *gsheetsSession) clearRange(ctx context.Context, id string, a args) *Result {
	rng, err := rangeArg(a)
	if err != nil {
		return errResult("%v", err)
	}
	m, err := s.meta(ctx, id)
	if err != nil {
		return errResult("%v", err)
	}
	rng, bad := m.resolve(rng)
	if bad != nil {
		return bad
	}
	var out struct {
		ClearedRange string `json:"clearedRange"`
	}
	if err := s.send(ctx, http.MethodPost, "/v4/spreadsheets/"+pathID(id)+"/values/"+url.PathEscape(rng)+":clear", nil, []byte("{}"), &out); err != nil {
		return errResult("%v", err)
	}
	where := out.ClearedRange
	if where == "" {
		where = rng
	}
	what := where
	if n, ok := rangeCells(where); ok {
		what = fmt.Sprintf("%s (%s)", where, plural(n, "cell", "cells"))
	}
	return sheetsResult(fmt.Sprintf("Cleared the values of %s in the spreadsheet %q; formatting is kept.", what, m.Title), m.link(m.tabOf(where)), "")
}

func (s *gsheetsSession) deleteRows(ctx context.Context, id string, a args) *Result {
	sheet := tabArg(a)
	if sheet == "" {
		return errResult("sheet is required: the name of the tab")
	}
	first, err := rowArg(a, "first_row")
	if err != nil {
		return errResult("%v", err)
	}
	if first == 0 {
		return errResult("first_row is required: the 1-based number of the first row to delete")
	}
	last, err := rowArg(a, "last_row")
	if err != nil {
		return errResult("%v", err)
	}
	if last == 0 {
		last = first
	}
	if last < first {
		return errResult("last_row (%d) comes before first_row (%d)", last, first)
	}
	n := last - first + 1
	if n > sheetsMaxRows {
		return errResult("at most %d rows can be deleted at once", sheetsMaxRows)
	}
	m, err := s.meta(ctx, id)
	if err != nil {
		return errResult("%v", err)
	}
	t, bad := m.gridTab(sheet)
	if bad != nil {
		return bad
	}
	if last > t.Rows {
		return errResult("the tab %q has %s; there is no row %d", t.Title, plural(t.Rows, "row", "rows"), last)
	}
	if n >= t.Rows {
		return errResult("the tab %q has %s and keeps at least one", t.Title, plural(t.Rows, "row", "rows"))
	}
	req := map[string]any{"deleteDimension": map[string]any{
		"range": map[string]any{"sheetId": *t.ID, "dimension": "ROWS", "startIndex": first - 1, "endIndex": last},
	}}
	if err := s.batch(ctx, id, req); err != nil {
		return errResult("%v", err)
	}
	what := fmt.Sprintf("row %d", first)
	if n > 1 {
		what = fmt.Sprintf("rows %d to %d (%d rows)", first, last, n)
	}
	return sheetsResult(fmt.Sprintf("Deleted %s of the tab %q in the spreadsheet %q; the rows below moved up.", what, t.Title, m.Title), m.link(t), "")
}

func (s *gsheetsSession) createSpreadsheet(ctx context.Context, a args) *Result {
	title := strings.TrimSpace(a.str("title"))
	if err := checkName("title", title, sheetsMaxTitle); err != nil {
		return errResult("%v", err)
	}
	sheet := tabArg(a)
	if sheet != "" {
		if err := checkName("sheet", sheet, sheetsMaxName); err != nil {
			return errResult("%v", err)
		}
	}
	rows, err := sheetRows(a, "rows")
	if err != nil {
		return errResult("%v", err)
	}
	body := map[string]any{"properties": map[string]any{"title": title}}
	first := map[string]any{}
	if sheet != "" {
		first["title"] = sheet
	}
	if g := newGrid(rows); g != nil {
		first["gridProperties"] = g
	}
	if len(first) > 0 {
		body["sheets"] = []any{map[string]any{"properties": first}}
	}
	b, _ := json.Marshal(body)
	var out struct {
		SpreadsheetID string `json:"spreadsheetId"`
		Properties    struct {
			Title string `json:"title"`
		} `json:"properties"`
		Sheets []struct {
			Properties struct {
				SheetID *int64 `json:"sheetId"`
				Title   string `json:"title"`
			} `json:"properties"`
		} `json:"sheets"`
	}
	if err := s.send(ctx, http.MethodPost, "/v4/spreadsheets", url.Values{"fields": {"spreadsheetId,properties.title,sheets.properties(sheetId,title)"}}, b, &out); err != nil {
		return errResult("%v", err)
	}
	if !sheetsIDRe.MatchString(out.SpreadsheetID) {
		return errResult("Google did not return the new spreadsheet's id; look for %q in Google Drive", title)
	}
	m := &sheetMeta{ID: out.SpreadsheetID, Title: title}
	if out.Properties.Title != "" {
		m.Title = out.Properties.Title
	}
	t := &sheetTab{Title: sheet}
	if len(out.Sheets) > 0 {
		t.ID, t.Title = out.Sheets[0].Properties.SheetID, out.Sheets[0].Properties.Title
	}
	drive := "Google Drive"
	if s.account != "" {
		drive = "the Google Drive of " + s.account
	}
	done := fmt.Sprintf("Created the spreadsheet %q (id %s) in %s", m.Title, m.ID, drive)
	if t.Title != "" {
		done += fmt.Sprintf(", with the tab %q", t.Title)
	}
	if len(rows) == 0 {
		return sheetsResult(done+".", m.link(t), "")
	}
	where, cells, guarded, err := s.putRows(ctx, m.ID, fillRange(t.Title, 1, rows), rows)
	if err != nil {
		return sheetsResult(done+fmt.Sprintf(", but the rows could not be written: %v.", err), m.link(t), "")
	}
	return sheetsResult(done+fmt.Sprintf("; wrote %s in %s.", plural(cells, "cell", "cells"), where), m.link(t), guardNote(guarded, where))
}

// ---- requests ----

// send makes one request to the Sheets API and decodes the answer into
// out (when not nil); a refusal is an error carrying Google's message.
func (s *gsheetsSession) send(ctx context.Context, method, path string, q url.Values, body []byte, out any) error {
	st, data, err := s.sheets.do(ctx, method, path, q, body, nil)
	if err != nil {
		return err
	}
	if st >= 300 {
		return httpErr(st, data)
	}
	if out != nil {
		_ = json.Unmarshal(data, out)
	}
	return nil
}

// batch sends requests of spreadsheets.batchUpdate, which Google applies
// all or none.
func (s *gsheetsSession) batch(ctx context.Context, id string, reqs ...any) error {
	b, _ := json.Marshal(map[string]any{"requests": reqs})
	return s.send(ctx, http.MethodPost, "/v4/spreadsheets/"+pathID(id)+":batchUpdate", nil, b, nil)
}

// growth is what grows a tab to hold cells up to lastRow and lastCol
// (1-based): the appendDimension requests for the rows and columns it
// lacks, and what they add ("2 rows and 1 column"). Google refuses to
// write past a tab's grid (append aside). A tab whose grid is unknown is
// left as it is.
func growth(t *sheetTab, lastRow, lastCol int) ([]any, string) {
	if t == nil || t.ID == nil || t.Rows == 0 || t.Cols == 0 {
		return nil, ""
	}
	var reqs []any
	var added []string
	for _, d := range []struct {
		dim, one, many string
		n              int
	}{{"ROWS", "row", "rows", lastRow - t.Rows}, {"COLUMNS", "column", "columns", lastCol - t.Cols}} {
		if d.n > 0 {
			reqs = append(reqs, map[string]any{"appendDimension": map[string]any{"sheetId": *t.ID, "dimension": d.dim, "length": d.n}})
			added = append(added, plural(d.n, d.one, d.many))
		}
	}
	return reqs, strings.Join(added, " and ")
}

// grow adds to a tab the rows and columns rows of cells written from
// column col (0-based) and row row (1-based) need; it says what it added,
// "" when nothing.
func (s *gsheetsSession) grow(ctx context.Context, id string, t *sheetTab, col, row int, rows [][]any) (string, error) {
	reqs, added := growth(t, row+len(rows)-1, col+rowsWidth(rows))
	if len(reqs) == 0 {
		return "", nil
	}
	if err := s.batch(ctx, id, reqs...); err != nil {
		return "", err
	}
	return added, nil
}

// newGrid is the grid of a new tab for rows written from its A1: Google's
// own, wider when a row has more cells than it has columns; nil when
// Google's fits.
func newGrid(rows [][]any) map[string]any {
	if w := rowsWidth(rows); w > sheetsGridCols {
		return map[string]any{"rowCount": sheetsGridRows, "columnCount": w}
	}
	return nil
}

// putRows writes rows at a range, as typed (USER_ENTERED), once through
// the formula guard. It returns the range Google says it wrote, how many
// cells, and the cells the guard wrote as text.
func (s *gsheetsSession) putRows(ctx context.Context, id, rng string, rows [][]any) (string, int, []guardedCell, error) {
	values, guarded := guardRows(rows)
	b, _ := json.Marshal(map[string]any{"range": rng, "majorDimension": "ROWS", "values": values})
	var out struct {
		UpdatedRange string `json:"updatedRange"`
		UpdatedCells int    `json:"updatedCells"`
	}
	if err := s.send(ctx, http.MethodPut, "/v4/spreadsheets/"+pathID(id)+"/values/"+url.PathEscape(rng), url.Values{"valueInputOption": {"USER_ENTERED"}}, b, &out); err != nil {
		return "", 0, nil, err
	}
	if out.UpdatedRange == "" {
		out.UpdatedRange = rng
	}
	if out.UpdatedCells == 0 {
		out.UpdatedCells = countCells(rows)
	}
	return out.UpdatedRange, out.UpdatedCells, guarded, nil
}

// sheetsResult is a write's answer: what was done, the link, and which
// cells the formula guard wrote as text.
func sheetsResult(done, link, note string) *Result {
	text := done
	if link != "" {
		text += "\nLink: " + link
	}
	if note != "" {
		text += "\n" + note
	}
	return &Result{Text: text}
}

// guardNote says which cells the formula guard wrote as text and why, so
// the person is told; "" when it wrote none. at is the range the rows were
// written at, which places each cell.
func guardNote(cells []guardedCell, at string) string {
	if len(cells) == 0 {
		return ""
	}
	prefix, col, row, placed := rangeStart(at)
	const shown = 20
	names := make([]string, 0, min(len(cells), shown)+1)
	for i, c := range cells {
		if i == shown {
			names = append(names, fmt.Sprintf("and %d more", len(cells)-shown))
			break
		}
		where := fmt.Sprintf("row %d, cell %d of the rows sent", c.Row+1, c.Col+1)
		if placed {
			where = prefix + colName(col+c.Col) + strconv.Itoa(row+c.Row)
		}
		names = append(names, where+" ("+c.Fn+")")
	}
	return "Written as text, not as formulas: " + strings.Join(names, ", ") + ". A formula calling IMPORTXML, IMPORTHTML, IMPORTDATA, IMPORTFEED, IMPORTRANGE, IMAGE, HYPERLINK, WEBSERVICE or another IMPORT function (or, in Excel, WEBSERVICE, RTD, CALL, REGISTER or DDE) reaches outside the spreadsheet and could send its data to another site, so it is never written as a formula here; if the person trusts it, they can type it in the spreadsheet themselves."
}

// ---- the spreadsheet ----

// sheetsMetaFields is what a write reads of a spreadsheet first: its title,
// and its tabs with their id (the gid of a link), type and size.
const sheetsMetaFields = "properties.title,sheets.properties(sheetId,title,index,sheetType,gridProperties(rowCount,columnCount))"

type sheetTab struct {
	ID    *int64 // nil when Google did not say
	Title string
	Index int
	Type  string // GRID, OBJECT (a chart) or DATA_SOURCE
	Rows  int
	Cols  int
}

type sheetMeta struct {
	ID    string
	Title string
	Tabs  []sheetTab
}

// meta reads a spreadsheet's title and tabs.
func (s *gsheetsSession) meta(ctx context.Context, id string) (*sheetMeta, error) {
	var out struct {
		Properties struct {
			Title string `json:"title"`
		} `json:"properties"`
		Sheets []struct {
			Properties struct {
				SheetID        *int64 `json:"sheetId"`
				Title          string `json:"title"`
				Index          int    `json:"index"`
				SheetType      string `json:"sheetType"`
				GridProperties struct {
					RowCount    int `json:"rowCount"`
					ColumnCount int `json:"columnCount"`
				} `json:"gridProperties"`
			} `json:"properties"`
		} `json:"sheets"`
	}
	if err := s.sheets.getJSON(ctx, "/v4/spreadsheets/"+pathID(id), url.Values{"fields": {sheetsMetaFields}}, &out); err != nil {
		return nil, err
	}
	m := &sheetMeta{ID: id, Title: out.Properties.Title}
	for _, sh := range out.Sheets {
		p := sh.Properties
		m.Tabs = append(m.Tabs, sheetTab{ID: p.SheetID, Title: p.Title, Index: p.Index, Type: p.SheetType, Rows: p.GridProperties.RowCount, Cols: p.GridProperties.ColumnCount})
	}
	return m, nil
}

// tab finds a tab by name: exactly, else ignoring case, as Sheets does.
func (m *sheetMeta) tab(name string) *sheetTab {
	for i := range m.Tabs {
		if m.Tabs[i].Title == name {
			return &m.Tabs[i]
		}
	}
	for i := range m.Tabs {
		if strings.EqualFold(m.Tabs[i].Title, name) {
			return &m.Tabs[i]
		}
	}
	return nil
}

// tabOf is the tab a range in A1 notation names, when the spreadsheet has
// it.
func (m *sheetMeta) tabOf(rng string) *sheetTab {
	if tab, _, ok := splitRange(rng); ok {
		return m.tab(tab)
	}
	return m.tab(strings.TrimSpace(rng))
}

// gridTab finds a tab whose rows can be inserted or deleted: one of cells
// (not a chart) whose id Google gave.
func (m *sheetMeta) gridTab(name string) (*sheetTab, *Result) {
	t := m.tab(name)
	switch {
	case t == nil:
		return nil, m.noTab(name)
	case t.Type != "" && t.Type != "GRID":
		return nil, errResult("the tab %q of the spreadsheet %q holds no cells (it is a chart or a data source)", t.Title, m.Title)
	case t.ID == nil:
		return nil, errResult("Google did not give the id of the tab %q; try again", t.Title)
	}
	return t, nil
}

// resolve checks the tab a range names before writing there. A bare name
// that is one of the tabs becomes that whole tab, quoted; one that is also
// a cell (a tab named Q1, which Google reads unquoted as cell Q1 of the
// first tab) is refused rather than guessed. A range without a tab (A1:C3,
// a named range) goes to Google as it is.
func (m *sheetMeta) resolve(rng string) (string, *Result) {
	if tab, _, ok := splitRange(rng); ok {
		if m.tab(tab) == nil {
			return "", m.noTab(tab)
		}
		return rng, nil
	}
	t := m.tab(rng)
	switch {
	case t == nil:
		return rng, nil
	case isCells(rng):
		return "", errResult("%q is both a tab of the spreadsheet %q and a cell: write %s for the whole tab, %s!A1:C3 for cells in it, or name the tab of the cell (like Sheet1!%s)", rng, m.Title, quoteTab(t.Title), quoteTab(t.Title), rng)
	}
	return quoteTab(t.Title), nil
}

// target is the tab a range names and the column (0-based) and row
// (1-based) it starts at; ok is false when they cannot be told (no tab, a
// named range).
func (m *sheetMeta) target(rng string) (t *sheetTab, col, row int, ok bool) {
	tab, _, named := splitRange(rng)
	if !named {
		return nil, 0, 0, false
	}
	if t = m.tab(tab); t == nil {
		return nil, 0, 0, false
	}
	_, col, row, ok = rangeStart(rng)
	return t, col, row, ok
}

// noTab answers a tab the spreadsheet does not have, with the ones it has.
func (m *sheetMeta) noTab(name string) *Result {
	names := make([]string, 0, len(m.Tabs))
	for _, t := range m.Tabs {
		names = append(names, strconv.Quote(t.Title))
	}
	if len(names) > 20 {
		names = append(names[:20], "…")
	}
	return errResult("the spreadsheet %q has no tab named %q; its tabs: %s", m.Title, name, strings.Join(names, ", "))
}

// link is the spreadsheet's address, opened on a tab when its id is known.
func (m *sheetMeta) link(t *sheetTab) string {
	u := "https://docs.google.com/spreadsheets/d/" + m.ID + "/edit"
	if t != nil && t.ID != nil {
		u += "#gid=" + strconv.FormatInt(*t.ID, 10)
	}
	return u
}

// ---- arguments ----

// sheetsIDRe is the shape of a spreadsheet id, a Drive file id.
var sheetsIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// spreadsheetID reads the spreadsheet a tool names: its id, which is also
// its Google Drive file id, or its link (docs.google.com/spreadsheets/d/…,
// or a Drive link to it), which a person often pastes and a model passes
// on.
func spreadsheetID(a args) (string, error) {
	s := strings.TrimSpace(a.str("spreadsheet"))
	if s == "" {
		return "", errors.New("spreadsheet is required: its id or its link")
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"):
		s = "https://" + s[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		s = "https://" + s[len("http://"):]
	case strings.HasPrefix(lower, "docs.google.com/"), strings.HasPrefix(lower, "drive.google.com/"):
		s = "https://" + s
	}
	if strings.HasPrefix(s, "https://") {
		if strings.Contains(s, "/d/e/") {
			return "", errors.New("a link published to the web does not carry the spreadsheet's id; use the link of the open spreadsheet, or its id")
		}
		s = driveFileID(s)
	}
	if !sheetsIDRe.MatchString(s) {
		return "", errors.New("spreadsheet must be a spreadsheet id or its link (https://docs.google.com/spreadsheets/d/…)")
	}
	return s, nil
}

// tabArg reads the tab a tool names; a name quoted as in A1 notation
// ('My tab') is taken too.
func tabArg(a args) string {
	s := strings.TrimSpace(a.str("sheet"))
	if len(s) > 2 && strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") {
		if tab, at, ok := tabEnd(s); ok && at == len(s) {
			return tab
		}
	}
	return s
}

// rangeArg reads a range in A1 notation.
func rangeArg(a args) (string, error) {
	rng := strings.TrimSpace(a.str("range"))
	switch {
	case rng == "":
		return "", errors.New("range is required, in A1 notation (like Q1!A1:C3)")
	case utf8.RuneCountInString(rng) > sheetsMaxRange:
		return "", fmt.Errorf("range is longer than %d characters", sheetsMaxRange)
	}
	return rng, nil
}

// rowArg reads a 1-based row number or count: a whole number from 1, given
// as a number or as text; 0 when absent. It is never rounded or clamped:
// a row that is not the one meant is refused.
func rowArg(a args, key string) (int, error) {
	raw, ok := a[key]
	if !ok || string(raw) == "null" {
		return 0, nil
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, fmt.Errorf("%s must be a whole number from 1", key)
		}
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			return 0, fmt.Errorf("%s must be a whole number from 1", key)
		}
		f = float64(n)
	}
	if f != math.Trunc(f) || f < 1 || f > 10_000_000 {
		return 0, fmt.Errorf("%s must be a whole number from 1", key)
	}
	return int(f), nil
}

// checkName checks a tab name or a spreadsheet title: required, at most
// max characters, no control characters.
func checkName(key, name string, max int) error {
	switch {
	case name == "":
		return fmt.Errorf("%s is required", key)
	case utf8.RuneCountInString(name) > max:
		return fmt.Errorf("%s is longer than %d characters", key, max)
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return fmt.Errorf("%s holds a control character", key)
	}
	return nil
}

// sheetRows reads rows of cells for a write: a list of rows, each a list
// of cells; nil when absent. A list sent as JSON text, as some models do,
// is read too.
func sheetRows(a args, key string) ([][]any, error) {
	raw, ok := a[key]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	var list []any
	if json.Unmarshal(raw, &list) != nil {
		var text string
		if json.Unmarshal(raw, &text) != nil || json.Unmarshal([]byte(text), &list) != nil {
			return nil, fmt.Errorf("%s must be a list of rows, each a list of cells", key)
		}
	}
	return boundRows(key, list)
}

// headerArg reads the header row of add_sheet: a list of cells (a list
// holding that one list is taken too); nil when absent.
func headerArg(a args) ([][]any, error) {
	raw, ok := a["header"]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	var cells []any
	if json.Unmarshal(raw, &cells) != nil {
		return nil, errors.New("header must be a list of cells")
	}
	if len(cells) == 1 {
		if inner, ok := cells[0].([]any); ok {
			cells = inner
		}
	}
	if len(cells) == 0 {
		return nil, nil
	}
	return boundRows("header", []any{cells})
}

// boundRows checks rows of cells: at most sheetsMaxRows rows of at most
// sheetsMaxCols cells, sheetsMaxCells cells and sheetsMaxText bytes of
// text in all, sheetsMaxCell characters in a cell. A cell is text, a
// number, true or false, or null (Google leaves that cell as it is).
func boundRows(key string, list []any) ([][]any, error) {
	if len(list) > sheetsMaxRows {
		return nil, fmt.Errorf("%s has %d rows; at most %d are written at once", key, len(list), sheetsMaxRows)
	}
	rows := make([][]any, 0, len(list))
	cells, text := 0, 0
	for i, r := range list {
		row, ok := r.([]any)
		if !ok {
			return nil, fmt.Errorf("%s must be a list of rows, each a list of cells (row %d is not a list)", key, i+1)
		}
		if len(row) > sheetsMaxCols {
			return nil, fmt.Errorf("%s: row %d has %d cells; at most %d per row", key, i+1, len(row), sheetsMaxCols)
		}
		if cells += len(row); cells > sheetsMaxCells {
			return nil, fmt.Errorf("%s has more than %d cells; write them in several calls", key, sheetsMaxCells)
		}
		for j, c := range row {
			switch v := c.(type) {
			case nil, bool, float64:
			case string:
				if utf8.RuneCountInString(v) > sheetsMaxCell {
					return nil, fmt.Errorf("%s: row %d, cell %d is longer than %d characters", key, i+1, j+1, sheetsMaxCell)
				}
				text += len(v)
			default:
				return nil, fmt.Errorf("%s: row %d, cell %d must be text, a number, true or false, or null", key, i+1, j+1)
			}
		}
		if text > sheetsMaxText {
			return nil, fmt.Errorf("%s holds more than %d MB of text; write it in several calls", key, sheetsMaxText>>20)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// rowsWidth is the number of columns rows of cells take: their longest
// row, at least 1.
func rowsWidth(rows [][]any) int {
	width := 1
	for _, r := range rows {
		width = max(width, len(r))
	}
	return width
}

// countCells counts the cells of rows.
func countCells(rows [][]any) int {
	n := 0
	for _, r := range rows {
		n += len(r)
	}
	return n
}

// ---- A1 notation ----

// quoteTab is a tab name as A1 notation writes it, always quoted, so that
// a tab named like a cell (Q1) or with spaces is read as a tab.
func quoteTab(name string) string { return "'" + strings.ReplaceAll(name, "'", "''") + "'" }

// fillRange is the range rows of cells cover from row first (1-based) of a
// tab, from column A: 'Tab'!A5:C7. Without a tab name, it is on the first
// tab.
func fillRange(tab string, first int, rows [][]any) string {
	cells := fmt.Sprintf("A%d:%s%d", first, colName(rowsWidth(rows)-1), first+len(rows)-1)
	if tab == "" {
		return cells
	}
	return quoteTab(tab) + "!" + cells
}

// tabEnd reads the tab of a range in A1 notation: its name, unquoted, and
// where the cells start, after the "!". ok is false when the range names
// no tab.
func tabEnd(rng string) (tab string, cellsAt int, ok bool) {
	if !strings.HasPrefix(rng, "'") {
		if i := strings.LastIndex(rng, "!"); i >= 0 {
			return rng[:i], i + 1, true
		}
		return "", 0, false
	}
	var b strings.Builder
	for i := 1; i < len(rng); i++ {
		if rng[i] != '\'' {
			b.WriteByte(rng[i])
			continue
		}
		if i+1 < len(rng) && rng[i+1] == '\'' {
			b.WriteByte('\'') // '' is a quote in the name
			i++
			continue
		}
		switch {
		case i+1 == len(rng):
			return b.String(), len(rng), true
		case rng[i+1] == '!':
			return b.String(), i + 2, true
		}
		return "", 0, false
	}
	return "", 0, false
}

// splitRange splits a range in A1 notation into its tab, unquoted, and its
// cells: 'My tab'!A1:C3 gives My tab and A1:C3. ok is false when the range
// names no tab: A1:C3, a named range, or a bare name, which A1 notation
// does not tell from a cell (Q1).
func splitRange(rng string) (tab, cells string, ok bool) {
	rng = strings.TrimSpace(rng)
	tab, at, ok := tabEnd(rng)
	if !ok {
		return "", rng, false
	}
	return tab, rng[at:], true
}

// a1Cell is one end of a range: a column, a row, or both, each possibly
// fixed with $.
var a1Cell = regexp.MustCompile(`^\$?([A-Za-z]{0,3})\$?([0-9]{0,7})$`)

// cellRef reads one end of a range: B2 is column 1 (0-based), row 2. A
// column alone has row 0, a row alone column -1.
func cellRef(s string) (col, row int, ok bool) {
	m := a1Cell.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil || m[1]+m[2] == "" {
		return 0, 0, false
	}
	col = -1
	if m[1] != "" {
		col = 0
		for _, c := range strings.ToUpper(m[1]) {
			col = col*26 + int(c-'A') + 1
		}
		col--
	}
	if m[2] != "" {
		if row, _ = strconv.Atoi(m[2]); row == 0 {
			return 0, 0, false
		}
	}
	return col, row, true
}

// rangeStart is where a range in A1 notation starts: its tab part as
// written, "!" included (empty when it names no tab), and the column
// (0-based) and row (1-based) of its first cell. Whole columns start on
// row 1, whole rows in column A, a whole tab at A1.
func rangeStart(rng string) (prefix string, col, row int, ok bool) {
	rng = strings.TrimSpace(rng)
	cells := rng
	if _, at, named := tabEnd(rng); named {
		prefix, cells = rng[:at], rng[at:]
		if !strings.HasSuffix(prefix, "!") {
			prefix += "!" // a bare quoted tab
		}
		if cells == "" {
			return prefix, 0, 1, true
		}
	}
	first, _, _ := strings.Cut(cells, ":")
	col, row, ok = cellRef(first)
	if !ok {
		return "", 0, 0, false
	}
	return prefix, max(col, 0), max(row, 1), true
}

// isCells reports cells in A1 notation without a tab: a cell (Q1) or a
// range (A1:C3, A:C, 2:5).
func isCells(s string) bool {
	from, to, isRange := strings.Cut(strings.TrimSpace(s), ":")
	c1, r1, ok := cellRef(from)
	if !isRange {
		return ok && c1 >= 0 && r1 > 0
	}
	_, _, ok2 := cellRef(to)
	return ok && ok2
}

// rangeCells counts the cells of a range bounded on every side
// (Q1!A2:C10 holds 27); ok is false for an open one (A:C, 2:5, a whole
// tab).
func rangeCells(rng string) (int, bool) {
	_, cells, _ := splitRange(rng)
	from, to, isRange := strings.Cut(cells, ":")
	c1, r1, ok := cellRef(from)
	if !ok || c1 < 0 || r1 == 0 {
		return 0, false
	}
	if !isRange {
		return 1, true
	}
	c2, r2, ok := cellRef(to)
	if !ok || c2 < 0 || r2 == 0 {
		return 0, false
	}
	return (abs(c2-c1) + 1) * (abs(r2-r1) + 1), true
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// isSheetsWrite reports a write tool of the Sheets connector.
func isSheetsWrite(name string) bool { return slices.Contains(sheetsWrites, name) }
