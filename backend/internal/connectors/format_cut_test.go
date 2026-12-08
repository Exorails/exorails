package connectors

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// A long cell is cut at 400 bytes on a character boundary: an accented
// letter across the limit is left out whole, never split.
func TestTableCutsCellsOnCharacters(t *testing.T) {
	long := strings.Repeat("a", 399) + "é" + strings.Repeat("b", 10)
	out := table([]string{"note"}, [][]any{{long}, {"déjà vu"}}, false)
	if !utf8.ValidString(out) {
		t.Fatal("a cut split a character")
	}
	if !strings.Contains(out, "| "+strings.Repeat("a", 399)+"… |") || !strings.Contains(out, "| déjà vu |") {
		t.Fatalf("cells: %q", out)
	}
}
