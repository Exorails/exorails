//go:build race

package extract

// Under the race detector the PDF library runs several times slower (time
// bounds are scaled by slowdown), and its shadow memory takes a child
// past its data limit long before a document's own bounds.
const (
	race     = true
	slowdown = 10
)
