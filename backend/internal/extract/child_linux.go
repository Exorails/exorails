//go:build linux

package extract

import (
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// hardenChild bounds and confines the child before it reads its input:
//   - it is the kernel's first choice when memory runs short (raising
//     oom_score_adj needs no privilege) and runs at a lower CPU priority;
//   - its data segment (RLIMIT_DATA: every heap mapping since Linux 4.7)
//     and its CPU time (RLIMIT_CPU: the kernel kills it at the limit,
//     whoever else is alive to do it) are hard limits, whatever the file;
//   - it is not dumpable, so a sibling child (another company's document)
//     can neither read its memory nor its /proc files;
//   - a seccomp filter refuses every system call that reaches outside the
//     process (sandbox).
//
// Lowering a limit needs no privilege, so the limits always apply; the
// filter is best effort and its error is reported.
//
// ready runs once the limits are set and before the filter: what the child
// must open (PDFium's compiled module) is opened there, under the limits.
func hardenChild(p childProcess, ready func()) childHardening {
	var h childHardening
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	if b, err := os.ReadFile("/proc/self/oom_score_adj"); err == nil {
		h.OOMScoreAdj = strings.TrimSpace(string(b))
	}
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
	if p.Memory > 0 {
		lim := uint64(p.Memory)
		if syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: lim, Max: lim}) == nil {
			h.Memory = p.Memory
		}
	}
	if p.CPU > 0 {
		lim := uint64(p.CPU)
		if syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: lim, Max: lim}) == nil {
			h.CPU = p.CPU
		}
	}
	// After oom_score_adj: a process that is not dumpable no longer owns
	// its /proc files and could not write it.
	h.Dumpable = unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) != nil
	if ready != nil {
		ready()
	}
	h.Sandbox = sandbox()
	return h
}

// ProtectParent makes the calling process not dumpable
// (PR_SET_DUMPABLE 0): its /proc files then belong to root and ptrace is
// refused, so an extraction child, which runs as the same user without
// privileges, can read neither the parent's environment (where every
// secret of the process comes from: database URL, vault key, model keys)
// nor its memory. A child started afterwards is dumpable again (execve
// resets the flag), which lets it set its own oom_score_adj. Core dumps
// of the process are off as a consequence. The runner calls it before
// the first child starts; the binaries that run extractions call it at
// start.
func ProtectParent() error {
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0)
}
