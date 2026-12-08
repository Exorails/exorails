package extract

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestCause: an unreadable file says why, in the reader's words, without
// the values its message quotes; the outcomes that already say it (a scan,
// a password) carry nothing more.
func TestCause(t *testing.T) {
	_, err := Parse("xlsx", []byte("Produit;Prix\nLampe;42\n"), Limits{})
	if !errors.Is(err, ErrCorrupt) || !strings.Contains(Cause(err), "zip: not a valid zip file") {
		t.Fatalf("not a zip: %v / %q", err, Cause(err))
	}
	broken := zipOf(t, map[string]string{"word/document.xml": `<?xml version="1.0"?><w:document ` + wNS + `><w:body><w:p><w:r><w:t>Le salarié</w:t></w:r></w:body></w:document>`})
	_, err = Parse("docx", broken, Limits{})
	if !errors.Is(err, ErrCorrupt) || !strings.Contains(Cause(err), "XML syntax error") || strings.Contains(Cause(err), "salarié") {
		t.Fatalf("bad XML: %v / %q", err, Cause(err))
	}
	if got := causeText("strconv.ParseFloat: parsing \"12,5 €\": invalid syntax\nsecond line"); got != `strconv.ParseFloat: parsing "…": invalid syntax second line` {
		t.Fatalf("causeText: %q", got)
	}
	if got := causeText("XML syntax error on line 3: invalid character entity &Rémunération; in 'Tom'"); got != "XML syntax error on line 3: invalid character entity &…; in '…'" {
		t.Fatalf("entities: %q", got)
	}
	if long := causeText(strings.Repeat("x", 500)); len([]rune(long)) != 161 {
		t.Fatalf("not cut: %d", len([]rune(long)))
	}
	for _, e := range []error{ErrNoText, ErrEncrypted, ErrTooLarge, ErrCorrupt, nil} {
		if Cause(e) != "" {
			t.Fatalf("%v has a cause", e)
		}
	}
	// Through the child: the cause travels with the code.
	_, err = testRunner(t).Run(context.Background(), "docx", broken)
	if !errors.Is(err, ErrCorrupt) || !strings.Contains(Cause(err), "XML syntax error") {
		t.Fatalf("child: %v / %q", err, Cause(err))
	}
}
