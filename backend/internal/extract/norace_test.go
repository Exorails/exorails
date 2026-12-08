//go:build !race

package extract

// See race_test.go.
const (
	race     = false
	slowdown = 1
)
