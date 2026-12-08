//go:build linux && (amd64 || arm64)

package extract

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sandbox installs a seccomp filter on every thread of the child process
// (and on the threads it starts later). The system calls in
// sandboxDenied fail with EPERM: none of them is needed to parse bytes
// read from stdin into text written to stdout, and each is what code run
// through a parser bug would need to reach something:
//   - opening a file: the /proc files of other processes (the environment
//     of a command run in the container holds every secret), and any file;
//   - a socket: the database, Redis and the Internet (a parsed document
//     could otherwise be sent anywhere);
//   - ptrace and the other ways into another process's memory or files;
//   - exec, io_uring (which opens files without open), and kernel
//     interfaces a Go program never uses (bpf, perf events, userfaultfd,
//     keys).
//
// Every other call is allowed, so the Go runtime (memory, threads,
// signals, timers) works as usual. System calls of another architecture
// (32-bit entry points, the x32 ABI) are refused whole. no_new_privs,
// which an unprivileged filter requires, is set first; the calling
// thread is locked so that both calls apply to the same thread, and TSYNC
// extends the filter to the others.
func sandbox() error {
	prog := sandboxProgram(sandboxDenied)
	fp := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	r, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&fp)))
	switch {
	case errno != 0:
		return fmt.Errorf("seccomp: %w", errno)
	case r != 0: // TSYNC could not synchronize this thread id
		return fmt.Errorf("seccomp: thread %d kept its filters", r)
	}
	return nil
}

// sandboxProgram is the BPF program of the filter: the architecture
// first, then the call number against each denied one.
func sandboxProgram(denied []uint32) []unix.SockFilter {
	stmt := func(code uint16, k uint32) unix.SockFilter { return unix.SockFilter{Code: code, K: k} }
	jeq := func(code uint16, k uint32, jt uint8) unix.SockFilter {
		return unix.SockFilter{Code: code, K: k, Jt: jt}
	}
	refuse := unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
	const (
		archOffset = 4 // struct seccomp_data: int nr; __u32 arch; …
		nrOffset   = 0
	)
	prog := []unix.SockFilter{
		stmt(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, archOffset),
		unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, K: sandboxArch, Jt: 1},
		stmt(unix.BPF_RET|unix.BPF_K, refuse),
		stmt(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, nrOffset),
	}
	n := len(denied)
	if sandboxX32 {
		// x32 calls carry this bit on the same architecture value.
		prog = append(prog, jeq(unix.BPF_JMP|unix.BPF_JGE|unix.BPF_K, 0x40000000, uint8(n+1)))
	}
	for i, nr := range denied {
		prog = append(prog, jeq(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, nr, uint8(n-i)))
	}
	return append(prog,
		stmt(unix.BPF_RET|unix.BPF_K, unix.SECCOMP_RET_ALLOW),
		stmt(unix.BPF_RET|unix.BPF_K, refuse))
}

// sandboxCommon are the denied calls both architectures have.
var sandboxCommon = []uint32{
	unix.SYS_OPENAT, unix.SYS_OPENAT2, unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT,
	unix.SYS_SOCKET,
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV, unix.SYS_PROCESS_MADVISE,
	unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_GETFD,
	unix.SYS_EXECVE, unix.SYS_EXECVEAT,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD,
	unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
}

var errNoSandbox = errors.New("no seccomp filter on this platform")
