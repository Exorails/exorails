//go:build !linux || !(amd64 || arm64)

package extract

import "errors"

// sandbox has no filter to install on this platform: the child runs with
// its limits only.
func sandbox() error { return errNoSandbox }

var errNoSandbox = errors.New("no seccomp filter on this platform")
