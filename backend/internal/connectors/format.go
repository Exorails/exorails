package connectors

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// table renders rows as a markdown table (readable by any model), falling
// back to JSON lines when there are many columns.
func table(columns []string, rows [][]any, truncated bool) string {
	var b strings.Builder
	if len(columns) > 24 {
		for _, r := range rows {
			m := map[string]any{}
			for i, c := range columns {
				if i < len(r) {
					m[c] = cell(r[i])
				}
			}
			j, _ := json.Marshal(m)
			b.Write(j)
			b.WriteByte('\n')
		}
	} else {
		b.WriteString("| " + strings.Join(columns, " | ") + " |\n|")
		for range columns {
			b.WriteString(" --- |")
		}
		b.WriteByte('\n')
		for _, r := range rows {
			b.WriteString("|")
			for i := range columns {
				v := ""
				if i < len(r) {
					v = fmt.Sprint(cell(r[i]))
				}
				v = strings.ReplaceAll(strings.ReplaceAll(v, "|", "\\|"), "\n", " ")
				if len(v) > 400 {
					v = cutBytes(v, 400) + "…" // on a character boundary
				}
				b.WriteString(" " + v + " |")
			}
			b.WriteByte('\n')
		}
	}
	b.WriteString(fmt.Sprintf("\n%d row(s)", len(rows)))
	if truncated {
		b.WriteString(" — truncated at the row limit; narrow the query or raise `limit`")
	}
	return clipOutput(b.String())
}

// cell makes a database value printable.
func cell(v any) any {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case []byte:
		if len(x) > 64 {
			return fmt.Sprintf("<%d bytes>", len(x))
		}
		return fmt.Sprintf("%x", x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case map[string]any, []any:
		j, _ := json.Marshal(x)
		return string(j)
	case fmt.Stringer:
		return x.String()
	}
	return v
}

// plural writes a count with its noun: "1 row", "1,284 rows".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return thousands(n) + " " + many
}

// thousands writes 1284 as "1,284".
func thousands(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		return "-" + s
	}
	return s
}
