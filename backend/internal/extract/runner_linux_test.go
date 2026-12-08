package extract

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func init() {
	// escape tries what code run through a parser bug would try, and
	// prints each outcome: the parent's environment and memory, any file,
	// the network, another process, another program.
	platformKinds["escape"] = func(_ []byte, w io.Writer) int {
		var parts []Part
		try := func(what string, err error) {
			parts = append(parts, Part{Kind: Para, Text: what + ": " + fmt.Sprint(err)})
		}
		ppid := os.Getppid()
		_, err := os.ReadFile("/proc/" + strconv.Itoa(ppid) + "/environ")
		try("environ", err)
		_, err = os.ReadFile("/proc/" + strconv.Itoa(ppid) + "/mem")
		try("mem", err)
		_, err = os.ReadFile("/etc/hostname")
		try("file", err)
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		if err == nil {
			syscall.Close(fd)
		}
		try("socket", err)
		try("ptrace", syscall.PtraceAttach(ppid))
		_, err = syscall.ForkExec("/bin/true", []string{"true"}, nil)
		try("exec", err)
		return writeChild(w, &Doc{Parts: parts}, nil)
	}
	// killed is stopped from outside before it answers, as the kernel's
	// OOM killer stops a child: a signal the runner did not send.
	platformKinds["killed"] = func([]byte, io.Writer) int {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
}

// TestChildCannotReadParentEnviron: the parent of the extraction children
// is not dumpable, so a process of the same user (what a child becomes
// after a parser exploit, without its sandbox) can neither read its
// environment, where every secret comes from, nor attach to it; a child
// started afterwards still sets its own oom_score_adj.
func TestChildCannotReadParentEnviron(t *testing.T) {
	t.Setenv("EXORAILS_TEST_SECRET", "proof")
	if err := ProtectParent(); err != nil {
		t.Fatal(err)
	}
	if d, err := unix.PrctlRetInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0); err != nil || d != 0 {
		t.Fatalf("dumpable %d %v", d, err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = []string{readerEnv + "=/proc/" + strconv.Itoa(os.Getpid()) + "/environ"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "permission denied") {
		t.Fatalf("a process of the same user read the parent's environment: %q", out)
	}
	d, err := testRunner(t).Run(context.Background(), "env", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Parts[1].Text; got != "oom_score_adj=1000" {
		t.Fatalf("child: %s", got)
	}
	if strings.Contains(d.Parts[0].Text, "proof") {
		t.Fatal("the child inherited the parent's environment")
	}
}

// TestChildSandbox: whatever runs in the child cannot open a file (the
// parent's environment and memory included), a socket, attach to its
// parent or start a program; parsing works as before.
func TestChildSandbox(t *testing.T) {
	d, err := testRunner(t).Run(context.Background(), "escape", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Parts {
		if !strings.HasSuffix(p.Text, ": operation not permitted") {
			t.Errorf("the sandbox let through %s", p.Text)
		}
	}
	e, err := testRunner(t).Run(context.Background(), "env", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Parts[2].Text; got != fmt.Sprintf("memory=%d cpu=20 dumpable=false sandbox=<nil>", defaultChildMemory) {
		t.Fatalf("hardening: %s", got)
	}
}

// TestRunnerBoundsMemory: the child's data segment is a hard limit, so a
// child that keeps allocating dies at it (ErrTooLarge), fast, instead of
// taking the host's memory; a normal document still parses.
func TestRunnerBoundsMemory(t *testing.T) {
	r := testRunner(t)
	r.Memory = 192 << 20
	start := time.Now()
	if d, err := r.Run(context.Background(), "hog", nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a child past its memory: %v %v", d, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the child died after %v", d)
	}
	if d, err := r.Run(context.Background(), "docx", docxOf(t, wPara("", "Texte."), "")); err != nil || d.Parts[0].Text != "Texte." {
		t.Fatalf("a document under the limit: %+v %v", d, err)
	}
}

// TestRunnerKilledChild: a child killed by a signal the runner did not
// send, before its CPU limit (what the kernel's OOM killer does when the
// host or the container runs short of memory, whoever used it), is
// ErrKilled: nothing says the file is too large. A child past its own
// memory limit is still ErrTooLarge (TestRunnerBoundsMemory), and one past
// its CPU limit ErrTimeout (TestRunnerCPULimit).
func TestRunnerKilledChild(t *testing.T) {
	r := testRunner(t)
	start := time.Now()
	if d, err := r.Run(context.Background(), "killed", nil); !errors.Is(err, ErrKilled) || errors.Is(err, ErrTooLarge) {
		t.Fatalf("a child killed from outside: %v %v", d, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the killed child was waited for %v", d)
	}
	// The runner goes on with the next file.
	if d, err := r.Run(context.Background(), "docx", docxOf(t, wPara("", "Texte."), "")); err != nil || d.Parts[0].Text != "Texte." {
		t.Fatalf("the next document: %+v %v", d, err)
	}
}

// TestRunnerCPULimit: the kernel kills a child at its CPU limit, even with
// a longer timeout (ErrTimeout).
func TestRunnerCPULimit(t *testing.T) {
	r := testRunner(t)
	r.Timeout, r.CPU = 30*time.Second, time.Second
	start := time.Now()
	if _, err := r.Run(context.Background(), "spin", nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("spin: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the child ran %v past a 1 s CPU limit", d)
	}
}
