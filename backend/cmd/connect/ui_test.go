package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/connect"
)

// A writer that is not a terminal gets no escape sequence, whatever the
// environment says: the agent runs under systemd and its journal must stay
// readable.
func TestPlainWhenNotATerminal(t *testing.T) {
	var buf bytes.Buffer
	u := newUI(&buf)
	if u.colour || u.live {
		t.Fatalf("a buffer is not a terminal: colour=%v live=%v", u.colour, u.live)
	}
	u.mark("connect test")
	st := u.step("Enrolling micro-01")
	st.ok("01a0-…")
	u.statusPanel(&connect.AgentState{
		MachineID: "m-1", Name: "bastion", Version: "test", RelayURL: "wss://mcp.exorails.net/connect/agent",
		Connected: true, LastHandshake: time.Now().Add(-90 * time.Second), StartedAt: time.Now().Add(-2 * time.Hour),
		Routes:      []connect.Route{{Name: "db", Host: "10.0.1.12", Port: 5432}},
		StreamsOpen: 2, StreamsTotal: 41, BytesIn: 2048, BytesOut: 1536,
	})
	out := buf.String()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("escape sequence in a non-terminal output:\n%q", out)
	}
	for _, want := range []string{"E X O R A I L S", "Enrolling micro-01", "bastion", "connected", "db", "10.0.1.12:5432", "2.0 kB in", "41 since start"} {
		if !strings.Contains(out, want) {
			t.Fatalf("panel lacks %q:\n%s", want, out)
		}
	}
}

// A disconnected agent says so, and a route-less one explains what to do
// rather than showing an empty list.
func TestPanelSpeaksWhenThereIsNothing(t *testing.T) {
	var buf bytes.Buffer
	u := newUI(&buf)
	u.statusPanel(&connect.AgentState{MachineID: "m-1", Name: "laptop", Version: "test", Connected: false, LastError: "dial tcp: refused"})
	out := buf.String()
	for _, want := range []string{"disconnected", "dial tcp: refused", "No route yet", "in the console, on the gateway's Private network page"} {
		if !strings.Contains(out, want) {
			t.Fatalf("panel lacks %q:\n%s", want, out)
		}
	}
	noCommand(t, out[strings.Index(out, "No route yet"):])
}

// noCommand fails when words meant to send the person to the console read
// like something to type: a command of ours, a flag, a placeholder.
func noCommand(t *testing.T, words string) {
	t.Helper()
	for _, typed := range []string{"exorails-connect", "--", "<", "sudo"} {
		if strings.Contains(words, typed) {
			t.Fatalf("these words read like a command (%q):\n%s", typed, words)
		}
	}
}

// The last words of `up` send the person to the gateway's page, where the
// machine already is and where routes are declared: nothing to type here.
func TestClosingSendsBackToTheConsole(t *testing.T) {
	var buf bytes.Buffer
	u := newUI(&buf)
	u.closing(true, "Payroll", "https://app.exorails.net/gateways/payroll/network")
	out := buf.String()
	for _, want := range []string{
		"This machine is connected.",
		`Open the Private network page of the gateway "Payroll": it is already there.`,
		"Declare the routes it may reach on that page; nothing is reachable until you do.",
		"https://app.exorails.net/gateways/payroll/network",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("closing lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("escape sequence in a non-terminal output:\n%q", out)
	}
	noCommand(t, out)

	// An API that names no gateway: the same words, without the name or the link.
	buf.Reset()
	u.closing(true, "", "")
	out = buf.String()
	if !strings.Contains(out, "Open the gateway's Private network page: it is already there.") || strings.Contains(out, "http") {
		t.Fatalf("closing without a gateway:\n%s", out)
	}
	noCommand(t, out)

	// A name is printed quoted, so it cannot draw on the terminal.
	buf.Reset()
	u.closing(true, "prod\x1b[2J", "")
	if out = buf.String(); strings.Contains(out, "\x1b") {
		t.Fatalf("a gateway's name reached the terminal raw:\n%q", out)
	}
}

// A tunnel that is not up is never called connected, and the routes are
// still declared on the page.
func TestClosingWhenTheTunnelIsNotUp(t *testing.T) {
	var buf bytes.Buffer
	u := newUI(&buf)
	u.closing(false, "Payroll", "https://app.exorails.net/gateways/payroll/network")
	out := buf.String()
	if strings.Contains(out, "is connected") {
		t.Fatalf("a machine without a tunnel is called connected:\n%s", out)
	}
	for _, want := range []string{"enrolled, but its tunnel is not up yet", `It is already on the Private network page of the gateway "Payroll", offline until the tunnel is up.`, "Declare the routes it may reach on that page"} {
		if !strings.Contains(out, want) {
			t.Fatalf("closing lacks %q:\n%s", want, out)
		}
	}
	noCommand(t, out)
}

// `up` waits for the tunnel of the machine it just enrolled: the state left
// by a previous enrollment does not count, and the wait ends.
func TestWaitConnected(t *testing.T) {
	calls := 0
	read := func() (*connect.AgentState, error) {
		calls++
		switch {
		case calls == 1:
			return nil, os.ErrNotExist // the service has not written its state yet
		case calls == 2:
			return &connect.AgentState{MachineID: "m-old", Connected: true}, nil
		case calls == 3:
			return &connect.AgentState{MachineID: "m-new", Connected: false}, nil
		}
		return &connect.AgentState{MachineID: "m-new", Connected: true}, nil
	}
	if !waitConnected(read, "m-new", 5*time.Second, time.Millisecond) || calls != 4 {
		t.Fatalf("connected after %d reads", calls)
	}
	never := func() (*connect.AgentState, error) {
		return &connect.AgentState{MachineID: "m-old", Connected: true}, nil
	}
	start := time.Now()
	if waitConnected(never, "m-new", 30*time.Millisecond, 5*time.Millisecond) {
		t.Fatal("another machine's tunnel counted")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the wait did not end in time: %s", time.Since(start))
	}
}

func TestHumanBytes(t *testing.T) {
	for in, want := range map[int64]string{0: "0 B", 512: "512 B", 1024: "1.0 kB", 1536: "1.5 kB", 1048576: "1.0 MB", 3298534883328: "3.0 TB"} {
		if got := humanBytes(in); got != want {
			t.Fatalf("humanBytes(%d) = %s, want %s", in, got, want)
		}
	}
}

func TestAgoReadsLikeAPersonWouldSayIt(t *testing.T) {
	now := time.Now()
	for _, c := range []struct{ at, want string }{
		{"-5s", "5s"},
		{"-90s", "1m 30s"},
		{"-2h", "2h 0m"},
		{"-50h", "2d 2h"},
	} {
		d, err := time.ParseDuration(c.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := ago(now.Add(d)); got != c.want {
			t.Fatalf("ago(%s) = %s, want %s", c.at, got, c.want)
		}
	}
	if got := ago(now.Add(time.Hour)); got != "0s" { // a clock skew never prints a negative
		t.Fatalf("future time: %s", got)
	}
}
