package extract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
)

// The child's environment: exactly these three variables (GOMAXPROCS=1 is
// the third), set by Runner.Run; nothing of the parent's is inherited.
const (
	childEnv = "EXORAILS_EXTRACT_CHILD"
	kindEnv  = "EXORAILS_EXTRACT_KIND"
	// childArg is the child's first argument; its second is the limits as
	// JSON, its third the bounds of the process (childProcess) as JSON.
	childArg = "exorails-extract-child"
	// childHello is the first line a child prints, before reading its
	// input: without it the executable is not running MaybeChild.
	childHello = "exorails-extract/1\n"
	// sandboxWarning starts the line a child prints on stderr when its
	// seccomp filter could not be installed; the runner logs it once.
	sandboxWarning = "exorails-extract: no sandbox: "
	// pdfiumWarning starts the line a child prints on stderr when it could
	// not load PDFium; the runner logs it once.
	pdfiumWarning = "exorails-extract: pdfium: "
)

// defaultChildMemory is the child's data segment (RLIMIT_DATA) unless the
// runner says otherwise. A Go child maps about 75 MB before it reads
// anything; the largest files the sync accepts (25 MiB) need 140 to
// 300 MB (a 1,000-page PDF, a 30-sheet workbook, 25 MiB of markdown).
// Anything above is a file built to amplify, and dies fast.
const defaultChildMemory = 512 << 20

// childMaxStack bounds a goroutine stack in the child: a parser recursing
// on a hostile file dies quickly instead of growing to a gigabyte.
const childMaxStack = 64 << 20

// childProcess bounds the child process itself, whatever it parses: its
// data segment in bytes (RLIMIT_DATA) and its CPU time in seconds
// (RLIMIT_CPU). The runner passes it as the child's third argument.
type childProcess struct {
	Memory int64 `json:"memory"`
	CPU    int64 `json:"cpu"`
	// PDFium is the directory of PDFium's compiled module (pdfiumKind
	// only).
	PDFium string `json:"pdfium,omitempty"`
}

// childHardening is what hardenChild applied, for the package's tests.
type childHardening struct {
	OOMScoreAdj string // /proc/self/oom_score_adj read back
	Memory      int64  // the data segment limit set, in bytes; 0: none
	CPU         int64  // the CPU limit set, in seconds; 0: none
	Dumpable    bool   // the child is still dumpable (the prctl failed)
	Sandbox     error  // why no seccomp filter is on; nil: it is
}

// childHardened is what the running child applied; test kinds report it
// (the sandbox forbids them to read /proc).
var childHardened childHardening

// testKinds are extra kinds the package's own tests register before
// calling MaybeChild (a child that hangs, one that prints its
// environment). Nothing else sets them.
var testKinds map[string]func(data []byte, w io.Writer) int

// jobs are child kinds that return a result rather than a document: work
// on a file that reading it for its text does not do, like a workbook
// edited (sheets). Their package registers them from an init function, so
// the child, the same executable, knows them; Runner.Job runs them.
var jobs = map[string]func(data []byte) (any, error){}

// RegisterJob adds a job kind; call it from an init function. A job gets
// the child's bounds and sandbox: no file to open, no network, the
// runner's memory and CPU limits. Its error is its refusal, told to the
// caller as a JobError.
func RegisterJob(kind string, run func(data []byte) (any, error)) {
	if _, taken := jobs[kind]; taken || kind == pdfiumKind || Supported(kind) {
		panic("extract: job kind already taken: " + kind)
	}
	jobs[kind] = run
}

// runJob runs a job and prints its result; a job that panics refuses its
// input, whatever it was.
func runJob(out io.Writer, run func([]byte) (any, error), data []byte) int {
	var res childResult
	result, err := func() (v any, err error) {
		defer func() {
			if x := recover(); x != nil {
				v, err = nil, fmt.Errorf("the file could not be processed (%v)", x)
			}
		}()
		return run(data)
	}()
	if err == nil {
		res.Job, err = json.Marshal(result)
	}
	if err != nil {
		res = childResult{Error: "job", Detail: err.Error()}
	}
	b := encodeChild(res)
	if len(b) > maxJobOutput {
		b = encodeChild(childResult{Error: "too_large"})
	}
	_, _ = out.Write(b)
	return 0
}

// MaybeChild is the first statement of main() in every binary that runs
// extractions (and of TestMain in a test binary that sets a runner): in a
// child started by Runner.Run (EXORAILS_EXTRACT_CHILD=1) it parses stdin,
// prints the result on stdout and exits; otherwise it returns at once.
func MaybeChild() {
	if os.Getenv(childEnv) != "1" {
		return
	}
	os.Exit(runChild(os.Getenv(kindEnv), os.Args, os.Stdin, os.Stdout))
}

// runChild is the child's main: harden, read, parse, print. The input is
// read only once the limits and the sandbox are in place.
func runChild(kind string, args []string, in io.Reader, out io.Writer) int {
	if _, err := io.WriteString(out, childHello); err != nil {
		return 1
	}
	lim, proc := DefaultLimits(), childProcess{Memory: defaultChildMemory}
	if len(args) >= 3 && args[1] == childArg {
		var l Limits
		if json.Unmarshal([]byte(args[2]), &l) == nil {
			lim = l.orDefault()
		}
		if len(args) >= 4 {
			var p childProcess
			if json.Unmarshal([]byte(args[3]), &p) == nil && p.Memory > 0 {
				proc = p
			}
		}
	}
	// PDFium is loaded under the limits, before the filter forbids opening
	// its compiled module.
	var engine *pdfiumEngine
	childHardened = hardenChild(proc, func() {
		if kind != pdfiumKind {
			return
		}
		var err error
		if engine, err = openPDFium(proc.PDFium); err != nil {
			fmt.Fprintf(os.Stderr, "%s%v\n", pdfiumWarning, err)
		}
	})
	if err := childHardened.Sandbox; err != nil && !errors.Is(err, errNoSandbox) {
		fmt.Fprintf(os.Stderr, "%s%v\n", sandboxWarning, err)
	}
	// The collector works harder from three quarters of the hard limit,
	// so a large legitimate file stays under it.
	debug.SetMemoryLimit(proc.Memory - proc.Memory/4)
	debug.SetMaxStack(childMaxStack)
	data, err := io.ReadAll(io.LimitReader(in, lim.MaxBytes+1))
	if err != nil {
		return writeChild(out, nil, ErrCorrupt)
	}
	if f := testKinds[kind]; f != nil {
		return f(data, out)
	}
	if int64(len(data)) > lim.MaxBytes {
		return writeChild(out, nil, ErrTooLarge)
	}
	if run := jobs[kind]; run != nil {
		return runJob(out, run, data)
	}
	if kind == pdfiumKind {
		if engine == nil {
			return writeChild(out, nil, errPDFiumUnavailable)
		}
		doc, err := parsePDFium(engine, data, lim)
		return writeChild(out, doc, err)
	}
	doc, err := Parse(kind, data, lim)
	return writeChild(out, doc, err)
}

// writeChild prints a result within maxChildOutput: a document too large
// to print loses parts (or table rows) from its end and is marked
// truncated.
func writeChild(out io.Writer, doc *Doc, err error) int {
	var res childResult
	if err != nil {
		res.Error, res.Detail = errorCode(err), Cause(err)
	} else {
		res.Doc = doc
	}
	b := encodeChild(res)
	for len(b) > maxChildOutput && res.Doc != nil && len(res.Doc.Parts) > 0 {
		d := res.Doc
		d.Truncated = true
		last := &d.Parts[len(d.Parts)-1]
		if last.Kind == Table && len(last.Rows) > 1 {
			last.Rows = last.Rows[:len(last.Rows)/2]
		} else if len(d.Parts) > 1 {
			keep := max(len(d.Parts)*maxChildOutput/len(b), 1)
			d.Parts = d.Parts[:min(keep, len(d.Parts)-1)]
		} else {
			d.Parts = nil
		}
		d.Chars = CountChars(d.Parts)
		b = encodeChild(res)
	}
	if len(b) > maxChildOutput || res.Doc != nil && len(res.Doc.Parts) == 0 {
		b = encodeChild(childResult{Error: "too_large"})
	}
	if _, err := out.Write(b); err != nil {
		return 1
	}
	return 0
}

func encodeChild(res childResult) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(res)
	return buf.Bytes()
}
