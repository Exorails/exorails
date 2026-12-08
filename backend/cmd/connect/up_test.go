package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/connect"
)

// runUp runs `exorails-connect up` against a control plane that enrolls any
// token as machine m-7 of the gateway "Payroll", with the service replaced:
// started says whether it starts, state what it then publishes. It returns
// what the command printed.
func runUp(t *testing.T, started error, state func(calls int) *connect.AgentState) string {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/connect/enroll" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(connect.EnrollResponse{
			MachineID: "m-7", MachineToken: connect.NewMachineToken(), RelayURL: "wss://mcp.example/connect/agent",
			Gateway: "Payroll", ConsoleURL: "https://app.example/gateways/payroll/network",
		})
	}))
	defer api.Close()

	calls := 0
	prevRestart, prevState, prevWait := restart, publishedState, tunnelWait
	restart = func() error { return started }
	publishedState = func(string) (*connect.AgentState, error) {
		calls++
		if st := state(calls); st != nil {
			return st, nil
		}
		return nil, os.ErrNotExist
	}
	tunnelWait = 600 * time.Millisecond
	defer func() { restart, publishedState, tunnelWait = prevRestart, prevState, prevWait }()

	// The command prints to the process's standard output.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	printed := make(chan string)
	go func() { b, _ := io.ReadAll(r); printed <- string(b) }()
	cfg := filepath.Join(t.TempDir(), "etc", "connect.json")
	upErr := cmdUp([]string{"--token", "exe_test", "--api", api.URL, "--config", cfg, "--name", "bastion"})
	os.Stdout = stdout
	_ = w.Close()
	out := <-printed
	if upErr != nil {
		t.Fatalf("up: %v\n%s", upErr, out)
	}
	if saved, err := connect.LoadAgentConfig(cfg); err != nil || saved.MachineID != "m-7" {
		t.Fatalf("enrollment not saved: %+v, %v", saved, err)
	}
	return out
}

// lastLine is the last thing left on the person's screen.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n "), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// The command enrolls, starts the service, waits until its tunnel is up, and
// its last words send the person to the gateway's page: nothing in them asks
// for another command or another argument.
func TestUpEndsOnTheGatewaysPage(t *testing.T) {
	out := runUp(t, nil, func(calls int) *connect.AgentState {
		if calls < 3 {
			return nil // the service has not published its state yet
		}
		return &connect.AgentState{MachineID: "m-7", Connected: true}
	})
	for _, want := range []string{
		"Enrolling bastion", "m-7",
		"Starting the tunnel  connected",
		"This machine is connected.",
		`Open the Private network page of the gateway "Payroll": it is already there.`,
		"Declare the routes it may reach on that page; nothing is reachable until you do.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("up lacks %q:\n%s", want, out)
		}
	}
	if got := lastLine(out); got != "https://app.example/gateways/payroll/network" {
		t.Fatalf("the last line is %q, want the gateway's page:\n%s", got, out)
	}
	closing := out[strings.Index(out, "This machine is connected."):]
	noCommand(t, closing)
	for _, gone := range []string{"Attach this machine", "exorails-connect status"} {
		if strings.Contains(out, gone) {
			t.Fatalf("up still says %q:\n%s", gone, out)
		}
	}
}

// A service that could not be started, or a tunnel that does not come up in
// time, is said as it is: enrolled, not connected, and the routes still
// belong on the page.
func TestUpSaysWhenTheTunnelIsNotUp(t *testing.T) {
	for name, tc := range map[string]struct {
		started error
		hint    string
	}{
		"the service could not be started": {errors.New("not root"), "start it with: systemctl start exorails-connect"},
		"the tunnel does not come up":      {nil, "not connected yet, follow it with: journalctl -u exorails-connect -f"},
	} {
		t.Run(name, func(t *testing.T) {
			out := runUp(t, tc.started, func(int) *connect.AgentState {
				return &connect.AgentState{MachineID: "m-7", Connected: false}
			})
			for _, want := range []string{tc.hint, "This machine is enrolled, but its tunnel is not up yet.", `It is already on the Private network page of the gateway "Payroll", offline until the tunnel is up.`, "Declare the routes it may reach on that page"} {
				if !strings.Contains(out, want) {
					t.Fatalf("up lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "is connected") {
				t.Fatalf("a machine without a tunnel is called connected:\n%s", out)
			}
			noCommand(t, out[strings.Index(out, "This machine is enrolled"):])
		})
	}
}
