package main

// Terminal presentation for the agent's interactive commands. The house
// style is the one the product uses everywhere: a white page, hairlines,
// one accent. Here that means dim rules, letter-spaced small caps, a single
// accent colour, and nothing that moves unless a person is watching.
//
// Everything degrades: under systemd, in a pipe, with NO_COLOR or TERM=dumb,
// the same commands print plain lines and never emit an escape sequence.

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/connect"
)

// ---- capabilities ---------------------------------------------------------

// ui carries what the terminal can do. The zero value is safe: no colour,
// no animation, which is exactly what a log file wants.
type ui struct {
	w      io.Writer
	colour bool
	live   bool // redraws and spinners are allowed
}

func newUI(w io.Writer) *ui {
	tty := isTTY(w)
	return &ui{w: w, colour: tty && colourAllowed(), live: tty}
}

func isTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// colourAllowed honours the two conventions terminals actually agree on.
func colourAllowed() bool {
	if _, set := os.LookupEnv("NO_COLOR"); set {
		return false
	}
	return os.Getenv("TERM") != "dumb"
}

// ANSI sequences, all optional.
const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiAccent = "\x1b[38;5;33m" // the product's electric blue
	ansiGood   = "\x1b[38;5;35m"
	ansiWarn   = "\x1b[38;5;208m"
	ansiHide   = "\x1b[?25l"
	ansiShow   = "\x1b[?25h"
)

func (u *ui) paint(code, s string) string {
	if !u.colour || s == "" {
		return s
	}
	return code + s + ansiReset
}

func (u *ui) accent(s string) string { return u.paint(ansiAccent, s) }
func (u *ui) dim(s string) string    { return u.paint(ansiDim, s) }
func (u *ui) bold(s string) string   { return u.paint(ansiBold, s) }

func (u *ui) printf(format string, a ...any) { fmt.Fprintf(u.w, format, a...) }
func (u *ui) line(s string)                  { fmt.Fprintln(u.w, s) }

// ---- the mark -------------------------------------------------------------

const markWidth = 34

// mark is the wordmark: two hairlines around letter-spaced caps, the same
// device the marketing pages use for their section labels.
func (u *ui) mark(subtitle string) {
	rule := strings.Repeat("─", markWidth)
	u.line("")
	u.line(" " + u.dim(rule))
	word := u.paint(ansiAccent+ansiBold, "E X O R A I L S")
	if subtitle != "" {
		word += u.dim("  ·  " + subtitle)
	}
	u.line("  " + word)
	u.line(" " + u.dim(rule))
	u.line("")
}

// ---- steps ----------------------------------------------------------------

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// step shows one unit of work. On a terminal it spins until done, then
// rewrites its own line with the outcome; elsewhere it prints one line when
// it starts and one when it ends, which is what a journal wants.
type step struct {
	u    *ui
	text string
	stop chan struct{}
	done chan struct{}
}

func (u *ui) step(text string) *step {
	s := &step{u: u, text: text}
	if !u.live {
		u.printf("→ %s\n", text)
		return s
	}
	s.stop, s.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(s.done)
		t := time.NewTicker(90 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.u.printf("\r%s %s", s.u.accent(spinnerFrames[i%len(spinnerFrames)]), s.text)
			}
		}
	}()
	return s
}

// end closes a step with a mark and, optionally, a trailing detail.
func (s *step) end(symbol, colour, detail string) {
	if s.stop != nil {
		close(s.stop)
		<-s.done
		s.u.printf("\r\x1b[2K")
	}
	line := s.u.paint(colour, symbol) + " " + s.text
	if detail != "" {
		line += "  " + s.u.dim(detail)
	}
	s.u.line(line)
}

func (s *step) ok(detail string)   { s.end("✓", ansiGood, detail) }
func (s *step) warn(detail string) { s.end("!", ansiWarn, detail) }
func (s *step) fail(detail string) { s.end("✗", ansiWarn, detail) }

// ---- panels ---------------------------------------------------------------

// field prints one aligned label/value row.
func (u *ui) field(label, value string) {
	u.printf("  %s  %s\n", u.dim(fmt.Sprintf("%-11s", label)), value)
}

// statusPanel renders an agent state: the same text whether or not colour is
// on, so it can be asserted in a test.
func (u *ui) statusPanel(st *connect.AgentState) {
	u.mark("connect " + st.Version)
	dot, word := "●", "connected"
	colour := ansiGood
	if !st.Connected {
		dot, word, colour = "○", "disconnected", ansiWarn
	}
	relay := st.RelayURL
	if !st.LastHandshake.IsZero() {
		relay += u.dim(fmt.Sprintf("  (handshake %s ago)", ago(st.LastHandshake)))
	}
	u.field("Machine", u.bold(st.Name)+u.dim("  "+st.MachineID))
	u.field("Tunnel", u.paint(colour, dot+" "+word))
	u.field("Relay", relay)
	if st.LastError != "" {
		u.field("Last error", u.paint(ansiWarn, st.LastError))
	}
	if !st.StartedAt.IsZero() {
		u.field("Uptime", ago(st.StartedAt))
	}
	u.field("Traffic", fmt.Sprintf("%s in · %s out · %d stream(s) open, %d since start",
		humanBytes(st.BytesIn), humanBytes(st.BytesOut), st.StreamsOpen, st.StreamsTotal))
	u.line("")
	if len(st.Routes) == 0 {
		// Routes are never given to a command: say where they are declared.
		u.line("  " + u.dim("No route yet: nothing is reachable through this machine."))
		u.line("  " + u.dim("Declare the routes it may reach in the console, on the gateway's Private network page."))
	} else {
		u.line("  " + u.dim(fmt.Sprintf("%-11s", "Routes")) + "  " + u.dim(fmt.Sprintf("%d reachable through this machine", len(st.Routes))))
		for _, r := range st.Routes {
			u.printf("  %s %-18s %s\n", u.dim("│"), r.Name, u.accent(r.Target()))
		}
	}
	u.line("")
}

// closing is the last thing `up` says. It sends the person back to the
// console: the machine is already on the gateway's page, and what is left,
// the routes, is declared there, never on the command line.
func (u *ui) closing(connected bool, gateway, consoleURL string) {
	page := "the gateway's Private network page"
	if gateway != "" {
		page = fmt.Sprintf("the Private network page of the gateway %q", gateway)
	}
	u.line("")
	if connected {
		u.line("  " + u.bold("This machine is connected."))
		u.line("  Open " + page + ": it is already there.")
	} else {
		u.line("  " + u.bold("This machine is enrolled, but its tunnel is not up yet."))
		u.line("  It is already on " + page + ", offline until the tunnel is up.")
	}
	u.line("  Declare the routes it may reach on that page; nothing is reachable until you do.")
	if consoleURL != "" {
		u.line("")
		u.line("  " + u.accent(consoleURL))
	}
	u.line("")
}

// watch redraws the panel until ctx-like stop fires, leaving the cursor and
// the screen as it found them.
func (u *ui) watch(read func() (*connect.AgentState, error), every time.Duration, stop <-chan struct{}) error {
	if !u.live {
		st, err := read()
		if err != nil {
			return err
		}
		u.statusPanel(st)
		return nil
	}
	u.printf(ansiHide)
	defer u.printf(ansiShow)
	t := time.NewTicker(every)
	defer t.Stop()
	lines := 0
	for {
		st, err := read()
		if err != nil {
			return err
		}
		if lines > 0 {
			u.printf("\x1b[%dA\x1b[0J", lines) // rewind over the previous frame
		}
		counter := &lineCounter{Writer: u.w}
		prev := u.w
		u.w = counter
		u.statusPanel(st)
		u.line("  " + u.dim("watching — Ctrl-C to stop"))
		u.w = prev
		lines = counter.n
		select {
		case <-stop:
			return nil
		case <-t.C:
		}
	}
}

// lineCounter counts the lines written through it, so the next frame knows
// how far to rewind.
type lineCounter struct {
	io.Writer
	n int
}

func (c *lineCounter) Write(p []byte) (int, error) {
	c.n += strings.Count(string(p), "\n")
	return c.Writer.Write(p)
}

// ---- humanising -----------------------------------------------------------

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %sB", float64(n)/float64(div), []string{"k", "M", "G", "T"}[exp])
}

// ago renders a duration the way a person reads it: seconds, then minutes,
// then hours and days.
func ago(t time.Time) string {
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
}
