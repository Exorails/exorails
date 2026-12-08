//go:build !linux

package extract

// hardenChild has nothing to set outside Linux (development machines)
// but ready.
func hardenChild(_ childProcess, ready func()) childHardening {
	if ready != nil {
		ready()
	}
	return childHardening{Sandbox: errNoSandbox}
}

// ProtectParent has nothing to set outside Linux.
func ProtectParent() error { return nil }
