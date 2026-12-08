package extract

import (
	"context"
	"errors"
	"os"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func testRunner(t *testing.T) *Runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &Runner{Exe: exe, Timeout: 20 * time.Second, Slots: 2}
}

// TestRunnerChild: a real document parsed in the child equals the same
// document parsed in this process.
func TestRunnerChild(t *testing.T) {
	r := testRunner(t)
	data := docxOf(t, wPara("Titre1", "Contrat")+wPara("", "Le salarié est engagé.")+
		`<w:tbl><w:tr><w:tc>`+wPara("", "A")+`</w:tc><w:tc>`+wPara("", "B")+`</w:tc></w:tr><w:tr><w:tc>`+wPara("", "1")+`</w:tc><w:tc>`+wPara("", "2")+`</w:tc></w:tr></w:tbl>`, frenchStyles)
	got, err := r.Run(context.Background(), "docx", data)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Parse("docx", data, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("child %s\nin process %s", dump(got.Parts), dump(want.Parts))
	}
	// Errors travel as codes.
	if _, err := r.Run(context.Background(), "pdf", []byte("not a pdf")); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt: %v", err)
	}
	if _, err := r.Run(context.Background(), "docx", docxOf(t, `<w:p/>`, "")); !errors.Is(err, ErrNoText) {
		t.Fatalf("no text: %v", err)
	}
	if _, err := r.Run(context.Background(), "odt", []byte("x")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported: %v", err)
	}
	// The limits reach the child.
	r.Limits = Limits{MaxChars: 10}
	d, err := r.Run(context.Background(), "docx", data)
	if err != nil || !d.Truncated || d.Chars > 10 {
		t.Fatalf("limits in the child: %+v %v", d, err)
	}
	// A child that dies without an answer.
	if _, err := r.Run(context.Background(), "crash", nil); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("crash: %v", err)
	}
}

// TestRunnerEnvironment: the child gets exactly three variables, none of
// the parent's secrets, and volunteers for the OOM killer.
func TestRunnerEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://secret")
	t.Setenv("VAULT_MASTER_KEY", "c2VjcmV0")
	t.Setenv("EMBEDDING_KEY", "secret-key")
	d, err := testRunner(t).Run(context.Background(), "env", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Split(d.Parts[0].Text, "\n")
	sort.Strings(env)
	want := []string{"EXORAILS_EXTRACT_CHILD=1", "EXORAILS_EXTRACT_KIND=env", "GOMAXPROCS=1"}
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("child environment: %q", env)
	}
	if runtime.GOOS == "linux" && d.Parts[1].Text != "oom_score_adj=1000" {
		t.Fatalf("child %s", d.Parts[1].Text)
	}
}

func TestRunnerTimeout(t *testing.T) {
	r := testRunner(t)
	r.Timeout = 300 * time.Millisecond
	start := time.Now()
	if _, err := r.Run(context.Background(), "hang", []byte("x")); !errors.Is(err, ErrTimeout) {
		t.Fatalf("hang: %v", err)
	}
	if d := time.Since(start); d > r.Timeout+childWaitDelay+2*time.Second {
		t.Fatalf("the child outlived its timeout: %v", d)
	}
	// The caller's context wins over the timeout, and says so.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r.Timeout = time.Minute
	if _, err := r.Run(ctx, "hang", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("caller deadline: %v", err)
	}
}

func TestRunnerCaps(t *testing.T) {
	r := testRunner(t)
	if _, err := r.Run(context.Background(), "flood", nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("flood: %v", err)
	}
	// A file over MaxBytes never starts a child.
	r.Exe = "/nonexistent"
	r.Limits = Limits{MaxBytes: 4}
	if _, err := r.Run(context.Background(), "docx", []byte("12345")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over MaxBytes: %v", err)
	}
	// A child that cannot start is not a document problem.
	r.Limits = Limits{}
	if _, err := r.Run(context.Background(), "docx", []byte("x")); err == nil || errors.Is(err, ErrCorrupt) {
		t.Fatalf("missing executable: %v", err)
	}
	// An executable that does not answer as a child (MaybeChild missing
	// from its main) is not a corrupt document.
	if _, err := os.Stat("/bin/true"); err == nil {
		r.Exe = "/bin/true"
		if _, err := r.Run(context.Background(), "docx", []byte("x")); !errors.Is(err, errNoChild) {
			t.Fatalf("no child: %v", err)
		}
	}
	// A large document fits the output cap by losing its end.
	var rows [][]string
	for range 5000 {
		rows = append(rows, []string{strings.Repeat("a", 900), strings.Repeat("b", 900)})
	}
	var out capped
	out.max = 1 << 40
	writeChild(&out, &Doc{Parts: []Part{{Kind: Para, Text: "intro"}, {Kind: Table, Header: []string{"x", "y"}, Rows: rows}}}, nil)
	if out.buf.Len() > maxChildOutput {
		t.Fatalf("child output %d bytes", out.buf.Len())
	}
	if !strings.Contains(out.buf.String(), `"truncated":true`) || !strings.Contains(out.buf.String(), "intro") {
		t.Fatalf("shrunk output: %.200s", out.buf.String())
	}
}

// TestRunnerSlots: Slots bounds the children running at once.
func TestRunnerSlots(t *testing.T) {
	r := testRunner(t)
	r.Slots = 1
	r.Timeout = 400 * time.Millisecond
	var wg sync.WaitGroup
	start := time.Now()
	for range 2 {
		wg.Go(func() { _, _ = r.Run(context.Background(), "hang", nil) })
	}
	wg.Wait()
	if d := time.Since(start); d < 800*time.Millisecond {
		t.Fatalf("two children ran at once with one slot: %v", d)
	}
	// Waiting for a slot honours the caller's context.
	r.sem <- struct{}{}
	defer func() { <-r.sem }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := r.Run(ctx, "docx", []byte("x")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slot wait: %v", err)
	}
}

// TestExtract: without a default runner everything is parsed in process;
// with one, the binary kinds go to the child and the rest stays here.
func TestExtract(t *testing.T) {
	ctx := context.Background()
	data := docxOf(t, wPara("", "Texte du document."), "")
	SetDefault(nil)
	d, err := Extract(ctx, "docx", data)
	if err != nil || d.Parts[0].Text != "Texte du document." {
		t.Fatalf("in process: %+v %v", d, err)
	}
	if _, err := Extract(ctx, "other", data); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported: %v", err)
	}
	r := testRunner(t)
	r.Exe = "/nonexistent" // a child would fail to start
	r.Limits = Limits{MaxChars: 7}
	SetDefault(r)
	defer SetDefault(nil)
	if _, err := Extract(ctx, "docx", data); err == nil {
		t.Fatal("a binary kind must go to the child")
	}
	d, err = Extract(ctx, "text", []byte("Texte brut assez long."))
	if err != nil || !d.Truncated || d.Chars != 7 {
		t.Fatalf("text in process with the runner's limits: %+v %v", d, err)
	}
	// A runner that says Text (the worker's) sends every kind to the child.
	r.Text = true
	for _, kind := range []string{"csv", "tsv", "html", "markdown", "text"} {
		if _, err := Extract(ctx, kind, []byte("a,b\n1,2\n")); err == nil {
			t.Fatalf("%s must go to the child", kind)
		}
	}
	r.Exe = testRunner(t).Exe
	if d, err := Extract(ctx, "csv", []byte("a,b\n1,2\n")); err != nil || len(d.Parts) != 1 || d.Parts[0].Rows[0][1] != "2" {
		t.Fatalf("csv in the child: %+v %v", d, err)
	}
	r.Text = false
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Extract(canceled, "text", []byte("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

// Jobs registered for the tests: echo returns its input's length and
// text, refuse refuses it, boom panics.
func init() {
	RegisterJob("test-echo", func(data []byte) (any, error) {
		return map[string]any{"len": len(data), "text": string(data)}, nil
	})
	RegisterJob("test-refuse", func([]byte) (any, error) {
		return nil, errors.New("the sheet Ventes does not exist; the sheets are: Feuil1")
	})
	RegisterJob("test-boom", func([]byte) (any, error) {
		var m map[string]int
		m["x"] = 1 // a nil map: the job panics
		return nil, nil
	})
}

// A job runs in a child and gives back its result as JSON; its refusal
// comes back as a JobError with its words, a panic as a JobError too, and
// an unknown kind is refused before any child starts.
func TestRunnerJob(t *testing.T) {
	r := testRunner(t)
	ctx := context.Background()
	out, err := r.Job(ctx, "test-echo", []byte("bonjour"))
	if err != nil || string(out) != `{"len":7,"text":"bonjour"}` {
		t.Fatalf("echo: %s %v", out, err)
	}
	var je *JobError
	if _, err := r.Job(ctx, "test-refuse", nil); !errors.As(err, &je) || je.Msg != "the sheet Ventes does not exist; the sheets are: Feuil1" {
		t.Fatalf("refuse: %v", err)
	}
	if _, err := r.Job(ctx, "test-boom", nil); !errors.As(err, &je) || !strings.Contains(je.Msg, "could not be processed") {
		t.Fatalf("boom: %v", err)
	}
	if _, err := r.Job(ctx, "nope", nil); err == nil || errors.As(err, &je) {
		t.Fatalf("unknown job: %v", err)
	}
	// A job kind cannot take a parse's name.
	defer func() {
		if recover() == nil {
			t.Fatal("RegisterJob accepted xlsx")
		}
	}()
	RegisterJob("xlsx", func([]byte) (any, error) { return nil, nil })
}
