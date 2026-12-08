package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Runner parses files in a child process: the process's own executable
// started with MaybeChild's environment and nothing else, so no secret
// (database URL, vault key, model keys) is in its environment, and the
// parent is not dumpable (ProtectParent), so the child cannot read the
// parent's environment or memory through /proc or ptrace either. The child
// runs under hard memory and CPU limits and a seccomp filter
// (hardenChild), is killed at Timeout, its output is capped, and Slots
// bounds how many run at once.
type Runner struct {
	Exe     string        // os.Executable(); empty: looked up at each run
	Timeout time.Duration // worker 60 s, gateway 20 s; 0: 60 s
	Slots   int           // worker 2, gateway 1; 0: 1
	Limits  Limits        // zero fields: defaults
	// Memory is the child's data segment (RLIMIT_DATA), a hard limit:
	// every heap mapping counts, so a file that amplifies kills its child
	// (ErrTooLarge) instead of the host's memory. 0: 512 MiB.
	Memory int64
	// CPU is the child's CPU time (RLIMIT_CPU), rounded up to a second:
	// the kernel kills the child at it, whoever else is alive (ErrTimeout).
	// 0: the timeout.
	CPU time.Duration
	// Text also sends the text formats (csv, tsv, html, markdown, text) to
	// the child, not only the Office formats and PDF: one line of 25 MiB,
	// or 25 MiB of blank lines, costs a text parser 10 to 40 times its
	// size. The gateway reads text live, 2 MiB at most, in its own process,
	// and leaves it off.
	Text bool
	// PDFium is the directory PDFium's compiled module is cached in
	// (pdfium.go): a PDF the library cannot read, or finds no text in, is
	// read again by PDFium in a second child. Empty: no second reading.
	PDFium string

	once sync.Once
	sem  chan struct{}
}

// maxChildOutput caps what a child may print (its document; the hello
// line comes on top); maxJobOutput what a job may (a workbook, in base64).
const (
	maxChildOutput = 8 << 20
	maxJobOutput   = 48 << 20
)

// maxChildStderr is how much of a child's stderr is kept: the first line
// of a Go runtime failure, or the sandbox warning.
const maxChildStderr = 4 << 10

// errNoChild: the executable ran without answering as an extraction child.
// Not a document problem: a binary whose main() does not start with
// MaybeChild.
var errNoChild = errors.New("extract: the executable did not run as an extraction child (MaybeChild must be the first statement of main)")

// childWaitDelay is how long the parent waits for the child's output once
// it is killed.
const childWaitDelay = 2 * time.Second

var defaultRunner atomic.Pointer[Runner]

// protectOnce makes the parent not dumpable before its first child
// starts, whoever started it.
var protectOnce sync.Once

// sandboxLogged keeps the "no sandbox" warning to one per process.
var sandboxLogged sync.Once

// pdfiumLogged keeps the "PDFium could not be loaded" warning to one per
// process.
var pdfiumLogged sync.Once

// SetDefault makes r the runner Extract uses (nil: parse in this process).
// A runner protects its process at once (ProtectParent).
func SetDefault(r *Runner) {
	if r != nil {
		protect()
	}
	defaultRunner.Store(r)
}

// Default is the runner set by SetDefault, or nil.
func Default() *Runner { return defaultRunner.Load() }

func protect() {
	protectOnce.Do(func() {
		if err := ProtectParent(); err != nil {
			slog.Warn("extract: the process could not be made undumpable; a child could read its environment", "err", err)
		}
	})
}

// childResult is what a child prints: a document, or an error code.
type childResult struct {
	Error  string `json:"error,omitempty"`
	Detail string `json:"detail,omitempty"` // an unreadable file: what its reader said (Cause); a job's refusal
	*Doc
	Job json.RawMessage `json:"job,omitempty"` // a job's result
}

// The error codes a child prints.
var childErrors = map[string]error{
	"no_text":     ErrNoText,
	"encrypted":   ErrEncrypted,
	"unsupported": ErrUnsupported,
	"corrupt":     ErrCorrupt,
	"too_large":   ErrTooLarge,
	"timeout":     ErrTimeout,
	// A child that could not load PDFium: not the file's problem.
	"pdfium_unavailable": errPDFiumUnavailable,
}

func errorCode(err error) string {
	for code, e := range childErrors {
		if errors.Is(err, e) {
			return code
		}
	}
	return "corrupt"
}

// Run parses data in a child process. The caller's context bounds the wait
// for a slot and the run; the runner's Timeout bounds the run alone and
// gives ErrTimeout, as does the CPU limit. A child that dies without an
// answer is ErrCorrupt, or ErrTooLarge when it ran out of memory (the Go
// runtime's fatal error at the data limit), or ErrKilled when a signal the
// runner did not send killed it before its CPU limit (the kernel's OOM
// killer picks the children first, for the host's or the container's
// memory: not necessarily the file's doing). A child that cannot be
// started, or an executable that does not call MaybeChild first, is a
// plain error, not a document's.
//
// A PDF the library cannot read (ErrCorrupt) or finds no text in
// (ErrNoText) is read again by PDFium when the runner has its cache
// (Runner.PDFium), in a second child: PDFium's answer settles the file (a
// scan, a password, a file too large), except that one it cannot read
// either keeps the library's answer, and so does a PDFium that could not
// run at all (not loaded, timed out, killed). One the library read
// without measuring its glyphs (Doc.Approx) is read again too, and keeps
// the library's text unless PDFium read it.
func (r *Runner) Run(ctx context.Context, kind string, data []byte) (*Doc, error) {
	doc, err := r.run(ctx, kind, data)
	if kind != "pdf" || r.PDFium == "" {
		return doc, err
	}
	if err == nil && doc.Approx {
		if again, err2 := r.run(ctx, pdfiumKind, data); err2 == nil && 2*again.Chars >= doc.Chars {
			return again, nil
		}
		return doc, nil
	}
	if !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrNoText) {
		return doc, err
	}
	again, err2 := r.run(ctx, pdfiumKind, data)
	switch {
	case err2 == nil:
		return again, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case errors.Is(err2, ErrNoText), errors.Is(err2, ErrEncrypted), errors.Is(err2, ErrTooLarge):
		return nil, err2
	}
	return doc, err
}

// WarmPDFium fills PDFium's cache (Runner.PDFium) by reading a one-page PDF
// in a child: the first child to load PDFium compiles its module
// (seconds), every later one loads it compiled. The binaries call it at
// start, in the background; should it fail, the first PDF that needs
// PDFium compiles the module instead.
func (r *Runner) WarmPDFium(ctx context.Context) error {
	if r.PDFium == "" {
		return nil
	}
	if err := os.MkdirAll(r.PDFium, 0o700); err != nil {
		return fmt.Errorf("extract: pdfium cache: %w", err)
	}
	if _, err := r.run(ctx, pdfiumKind, warmPDF()); err != nil && !errors.Is(err, ErrNoText) {
		return fmt.Errorf("extract: warm pdfium: %w", err)
	}
	return nil
}

// run parses data in one child.
func (r *Runner) run(ctx context.Context, kind string, data []byte) (*Doc, error) {
	res, err := r.child(ctx, kind, data, maxChildOutput)
	if err != nil {
		return nil, err
	}
	if res.Error != "" {
		e, ok := childErrors[res.Error]
		if !ok {
			e = ErrCorrupt
		}
		if e == ErrCorrupt && res.Detail != "" {
			return nil, &corruptError{cause: causeText(res.Detail)}
		}
		return nil, e
	}
	if res.Doc == nil || len(res.Doc.Parts) == 0 {
		return nil, ErrNoText
	}
	res.Doc.Chars = CountChars(res.Doc.Parts)
	return res.Doc, nil
}

// JobError is what a job itself answered when it refused its input: its
// message, meant for the caller (and the person).
type JobError struct{ Msg string }

func (e *JobError) Error() string { return e.Msg }

// Job runs a registered job (RegisterJob) in a child, under the runner's
// bounds, with data on its stdin, and returns its result as JSON. A job
// that refuses its input is a JobError; a child that dies, times out or
// runs out of memory is ErrKilled, ErrTimeout or ErrTooLarge as for a
// parse.
func (r *Runner) Job(ctx context.Context, kind string, data []byte) (json.RawMessage, error) {
	if _, ok := jobs[kind]; !ok {
		return nil, fmt.Errorf("extract: no job %q", kind)
	}
	res, err := r.child(ctx, kind, data, maxJobOutput)
	if err != nil {
		return nil, err
	}
	switch res.Error {
	case "":
		return res.Job, nil
	case "job":
		return nil, &JobError{Msg: res.Detail}
	}
	if e, ok := childErrors[res.Error]; ok {
		return nil, e
	}
	return nil, ErrCorrupt
}

// child runs one child on data and returns what it printed, or the error
// that stopped it.
func (r *Runner) child(ctx context.Context, kind string, data []byte, outMax int) (*childResult, error) {
	lim := r.Limits.orDefault()
	if int64(len(data)) > lim.MaxBytes {
		return nil, ErrTooLarge
	}
	release, err := r.slot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	exe := r.Exe
	if exe == "" {
		if exe, err = os.Executable(); err != nil {
			return nil, fmt.Errorf("extract: find the executable: %w", err)
		}
	}
	protect()
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	proc := r.process(timeout)
	if kind == pdfiumKind {
		proc.PDFium = r.PDFium
	}
	limits, _ := json.Marshal(lim)
	bounds, _ := json.Marshal(proc)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, exe, childArg, string(limits), string(bounds))
	cmd.Env = []string{childEnv + "=1", kindEnv + "=" + kind, "GOMAXPROCS=1"}
	cmd.Stdin = bytes.NewReader(data)
	out := &capped{max: len(childHello) + outMax}
	cmd.Stdout = out
	stderr := &head{max: maxChildStderr}
	cmd.Stderr = stderr
	cmd.WaitDelay = childWaitDelay
	runErr := cmd.Run()
	if bytes.Contains(stderr.buf.Bytes(), []byte(sandboxWarning)) {
		sandboxLogged.Do(func() {
			slog.Warn("extract: children run without their seccomp filter", "detail", firstLine(stderr.buf.String(), sandboxWarning))
		})
	}
	if bytes.Contains(stderr.buf.Bytes(), []byte(pdfiumWarning)) {
		pdfiumLogged.Do(func() {
			slog.Warn("extract: PDFium could not be loaded; PDFs the library cannot read stay unread", "detail", firstLine(stderr.buf.String(), pdfiumWarning))
		})
	}
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case !bytes.HasPrefix(out.buf.Bytes(), []byte(childHello)) && !out.over:
		return nil, errNoChild // a child says hello before anything else
	case cctx.Err() != nil:
		return nil, ErrTimeout
	case out.over:
		return nil, ErrTooLarge
	}
	if runErr != nil {
		var exit *exec.ExitError
		if !errors.As(runErr, &exit) {
			return nil, fmt.Errorf("extract: run the child: %w", runErr)
		}
		if exit.ExitCode() == -1 { // killed by a signal we did not send
			// The kernel kills at the CPU limit; what the parent reads back
			// is measured in ticks, so a little under it.
			if limit := time.Duration(proc.CPU) * time.Second; cpuSpent(exit.ProcessState) >= limit-limit/10 {
				return nil, ErrTimeout
			}
			// Anything else stopped it from outside: the OOM killer above
			// all. The data limit never sends a signal (the runtime fails
			// at it, below), so this is not the file being too large.
			return nil, ErrKilled
		}
		if outOfMemory(stderr.buf.Bytes()) {
			return nil, ErrTooLarge
		}
		// A child that died without an answer: the runtime's first words.
		if line := childFailure(stderr.buf.String()); line != "" {
			return nil, &corruptError{cause: causeText(line)}
		}
		return nil, ErrCorrupt
	}
	var res childResult
	if err := json.Unmarshal(out.buf.Bytes()[len(childHello):], &res); err != nil {
		return nil, ErrCorrupt
	}
	return &res, nil
}

// process is the child's bounds: the memory limit, and a CPU limit of the
// CPU setting (the timeout by default) rounded up to a second.
func (r *Runner) process(timeout time.Duration) childProcess {
	p := childProcess{Memory: r.Memory, CPU: int64((r.CPU + time.Second - 1) / time.Second)}
	if p.Memory <= 0 {
		p.Memory = defaultChildMemory
	}
	if r.CPU <= 0 {
		p.CPU = int64((timeout + time.Second - 1) / time.Second)
	}
	return p
}

// cpuSpent is the CPU time a finished child used.
func cpuSpent(ps *os.ProcessState) time.Duration {
	if ps == nil {
		return 0
	}
	return ps.UserTime() + ps.SystemTime()
}

// outOfMemory reports a Go runtime that failed to map memory (the child
// reached its data limit) or to grow a stack (a file nested beyond the
// stack limit): the file is too large to read, not unreadable.
func outOfMemory(stderr []byte) bool {
	for _, s := range []string{"out of memory", "cannot allocate memory", "stack overflow", "goroutine stack exceeds"} {
		if bytes.Contains(stderr, []byte(s)) {
			return true
		}
	}
	return false
}

// firstLine is the line of s that starts with prefix, without it.
// childFailure is the first line of a dead child's stderr that is not one
// of its own warnings (the Go runtime's fatal error), or "".
func childFailure(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, sandboxWarning) && !strings.HasPrefix(line, pdfiumWarning) {
			return line
		}
	}
	return ""
}

func firstLine(s, prefix string) string {
	if i := strings.Index(s, prefix); i >= 0 {
		s = s[i+len(prefix):]
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// slot waits for a free child slot.
func (r *Runner) slot(ctx context.Context) (func(), error) {
	r.once.Do(func() { r.sem = make(chan struct{}, max(r.Slots, 1)) })
	select {
	case r.sem <- struct{}{}:
		return func() { <-r.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// capped keeps at most max bytes and fails the write beyond, which stops a
// child that prints too much.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

var errOutputCap = errors.New("extract: child output over the cap")

func (c *capped) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.max {
		c.over = true
		return 0, errOutputCap
	}
	return c.buf.Write(p)
}

// head keeps the first max bytes written to it and discards the rest
// without failing: a dying runtime prints its stacks after the one line
// that matters.
type head struct {
	buf bytes.Buffer
	max int
}

func (h *head) Write(p []byte) (int, error) {
	if room := h.max - h.buf.Len(); room > 0 {
		h.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
