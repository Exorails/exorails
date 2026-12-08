// Command connect is the Exorails Connect agent: it enrolls a machine on a
// customer's private network and keeps the tunnel to Exorails up so the
// environments attached to the machine can reach its declared routes.
// Linux only for now; runs as a systemd service without root.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Exorails/exorails/backend/internal/connect"
)

// version is stamped at build time: -ldflags "-X main.version=<sha>".
var version = "dev"

const defaultAPI = "https://api.exorails.net"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "up":
		err = cmdUp(os.Args[2:])
	case "run":
		err = cmdRun(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "update":
		err = cmdUpdate(os.Args[2:])
	case "version", "--version", "-v":
		fmt.Printf("exorails-connect %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `Exorails Connect — private network agent

Usage:
  exorails-connect up --token <enroll token> [--name <machine name>] [--force] [--run] [--allow-loopback]
  exorails-connect run [--config <path>]
  exorails-connect status [--config <path>] [--watch] [--json]
  exorails-connect update [--check]   (as root; the hourly timer runs it)
  exorails-connect version

up       Enroll this machine with a one-time token from the console
         (a gateway → Private network → Add a machine), save the machine
         credential to `+connect.SystemConfigPath+` (or ~/.config/exorails/
         when not root), start the service, wait for the tunnel and hand
         the terminal back. --run keeps the tunnel in the foreground
         instead. A machine already registered is refused unless nothing
         uses it any more, or --force.
run      Keep the tunnel up from an existing enrollment (used by systemd).
         In a terminal it draws the live panel; in a journal it logs.
status   Show connection state, routes, streams and traffic. --watch
         redraws every second, --json prints the raw state for scripts.

Routes are declared in the console, on the gateway's Private network page,
never on the command line: only those are reachable through the tunnel.
Loopback targets are refused unless --allow-loopback was given at enrollment.

Environment: EXORAILS_ENROLL_TOKEN, EXORAILS_API_URL, EXORAILS_LOG_LEVEL.
`)
}

func envOr(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}

func logger() *slog.Logger {
	lvl := slog.LevelInfo
	switch strings.ToLower(envOr("EXORAILS_LOG_LEVEL", "info")) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}

func cmdUp(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	token := fs.String("token", envOr("EXORAILS_ENROLL_TOKEN", ""), "one-time enrollment token from the console")
	name := fs.String("name", "", "machine name shown in the console (default: hostname)")
	api := fs.String("api", envOr("EXORAILS_API_URL", defaultAPI), "Exorails API URL")
	cfgPath := fs.String("config", connect.DefaultConfigPath(), "where to store the enrollment")
	// Kept for older installers; enrolling and exiting is now the default.
	_ = fs.Bool("enroll-only", true, "deprecated: `up` always hands the terminal back")
	runTunnel := fs.Bool("run", false, "keep the tunnel in the foreground instead of leaving it to systemd")
	force := fs.Bool("force", false, "enroll again even when this machine already holds an enrollment")
	allowLoopback := fs.Bool("allow-loopback", false, "let routes target 127.0.0.1 (agent on the database host)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*token) == "" {
		return errors.New("--token is required: create one in the console (a gateway → Private network → Add a machine)")
	}
	// An enrollment token is single-use, so decide before spending it. A
	// machine still attached to an environment is working: re-enrolling
	// would only add a twin. One detached from every environment, or one the
	// control plane has forgotten, is exactly what a fresh token repairs, so
	// that goes through on its own and the old registration is retired.
	replaces := ""
	if existing, err := connect.LoadAgentConfig(*cfgPath); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		me, cerr := connect.CheckEnrollment(ctx, existing)
		cancel()
		switch {
		case cerr == nil && me.EnvCount > 0 && !*force:
			return fmt.Errorf("this machine is already registered as %q (%s) and %d gateway(s) use it.\n"+
				"  Nothing to repair: its tunnel is up. Enrolling again would add a second machine;\n"+
				"  pass --force if that is really what you want.", me.Machine.Name, me.Machine.ID, me.EnvCount)
		case cerr == nil:
			replaces = existing.MachineToken
			if !*force {
				fmt.Printf("→ %q is registered but attached to no gateway; re-enrolling and retiring the old registration\n", me.Machine.Name)
			}
		case errors.Is(cerr, connect.ErrEnrollmentGone):
			fmt.Printf("→ the previous enrollment (%s) is gone from Exorails; enrolling again\n", existing.MachineID)
		case *force:
			replaces = existing.MachineToken
		default:
			return fmt.Errorf("this machine holds an enrollment (%s) and Exorails could not be reached to check it (%v).\n"+
				"  Try again in a moment, or pass --force to enroll anyway.", existing.MachineID, cerr)
		}
	} else if os.IsPermission(err) && !*force {
		return fmt.Errorf("this machine is already enrolled, and %s belongs to the service user.\n  Check it with: sudo exorails-connect status   (or: systemctl status exorails-connect)\n  To enroll again: sudo exorails-connect up --force --token <fresh token>", *cfgPath)
	}
	if err := connect.CanWriteConfig(*cfgPath); err != nil {
		return fmt.Errorf("the enrollment cannot be saved (%v): run with sudo, or pass --config <path>", err)
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	u := newUI(os.Stdout)
	u.mark("connect " + version)
	st := u.step(fmt.Sprintf("Enrolling %s", *name))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	res, err := connect.Enroll(ctx, *api, *token, *name, version, replaces)
	cancel()
	if err != nil {
		st.fail("")
		return err
	}
	st.ok(res.MachineID)
	cfg := &connect.AgentConfig{MachineID: res.MachineID, MachineToken: res.MachineToken, RelayURL: res.RelayURL, APIURL: res.APIURL, Name: *name, AllowLoopback: *allowLoopback}
	st = u.step("Saving the machine credential")
	if err := connect.SaveAgentConfig(*cfgPath, cfg); err != nil {
		st.fail("")
		return fmt.Errorf("save enrollment: %w", err)
	}
	handOff(*cfgPath)
	st.ok(*cfgPath)
	if *runTunnel {
		return runAgent(cfg, *cfgPath)
	}
	// Hand the terminal back: the tunnel belongs to the service. Wait for it
	// first, so the last words say what is true.
	st = u.step("Starting the tunnel")
	connected := false
	if err := restart(); err != nil {
		st.warn("start it with: systemctl start exorails-connect")
	} else if connected = waitConnected(func() (*connect.AgentState, error) { return publishedState(*cfgPath) }, res.MachineID, tunnelWait, 250*time.Millisecond); connected {
		st.ok("connected")
	} else {
		st.warn("not connected yet, follow it with: journalctl -u exorails-connect -f")
	}
	u.closing(connected, res.Gateway, res.ConsoleURL)
	return nil
}

// What `up` does to the machine once enrolled, replaceable in tests: restart
// the service, read the state it publishes, and how long to wait for its
// tunnel.
var (
	restart        = restartService
	publishedState = func(cfgPath string) (*connect.AgentState, error) {
		return connect.ReadState(connect.StatePath(cfgPath))
	}
	tunnelWait = 20 * time.Second
)

// waitConnected polls the state the running agent publishes until machineID
// holds a tunnel, or the wait runs out. The state of a previous enrollment
// (another machine id) never counts.
func waitConnected(read func() (*connect.AgentState, error), machineID string, wait, every time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if st, err := read(); err == nil && st.MachineID == machineID && st.Connected {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(every)
	}
}

// restartService restarts the systemd unit when there is one and we may.
// Any failure just means the caller is told to start it by hand.
func restartService() error {
	if os.Geteuid() != 0 {
		return errors.New("not root")
	}
	if _, err := os.Stat("/etc/systemd/system/exorails-connect.service"); err != nil {
		return err
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return err
	}
	return exec.Command("systemctl", "restart", "exorails-connect").Run()
}

// handOff gives the service user ownership of an enrollment written by
// root, so the systemd unit (User=exorails) can read it.
func handOff(path string) {
	if os.Geteuid() != 0 {
		return
	}
	u, err := user.Lookup("exorails")
	if err != nil {
		return
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	_ = os.Chown(filepath.Dir(path), uid, gid)
	_ = os.Chown(path, uid, gid)
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgPath := fs.String("config", connect.DefaultConfigPath(), "enrollment file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := connect.LoadAgentConfig(*cfgPath)
	if err != nil {
		return err
	}
	return runAgent(cfg, *cfgPath)
}

func runAgent(cfg *connect.AgentConfig, cfgPath string) error {
	log := logger()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	a := connect.NewAgent(cfg, connect.AgentOptions{Version: version, Logger: log, StatePath: connect.StatePath(cfgPath)})
	log.Info("exorails-connect starting", "version", version, "machine", cfg.MachineID, "relay", cfg.RelayURL)

	// Under systemd the logs above are the whole story. In front of a person,
	// show the live panel instead and keep the logs on stderr behind it.
	u := newUI(os.Stdout)
	if u.live {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = u.watch(func() (*connect.AgentState, error) { st := a.State(); return &st, nil }, 500*time.Millisecond, ctx.Done())
		}()
		err := a.Run(ctx)
		<-done
		return err
	}
	err := a.Run(ctx)
	log.Info("exorails-connect stopped")
	return err
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	cfgPath := fs.String("config", connect.DefaultConfigPath(), "enrollment file")
	asJSON := fs.Bool("json", false, "print the raw state")
	watch := fs.Bool("watch", false, "redraw the panel every second until Ctrl-C")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := connect.StatePath(*cfgPath)
	st, err := connect.ReadState(path)
	if err != nil {
		if os.IsPermission(err) {
			return fmt.Errorf("cannot read %s: run with sudo", path)
		}
		if os.IsNotExist(err) {
			if _, cerr := os.Stat(*cfgPath); cerr != nil {
				if os.IsPermission(cerr) {
					return fmt.Errorf("this machine is enrolled, but %s belongs to the service user: run `sudo exorails-connect status`, or `systemctl status exorails-connect`", *cfgPath)
				}
				return errors.New("not enrolled: run `exorails-connect up --token <token>`")
			}
			return fmt.Errorf("agent not running (no status at %s): systemctl status exorails-connect", path)
		}
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	u := newUI(os.Stdout)
	if *watch {
		stop := make(chan struct{})
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		go func() { <-sig; close(stop) }()
		return u.watch(func() (*connect.AgentState, error) { return connect.ReadState(path) }, time.Second, stop)
	}
	u.statusPanel(st)
	if time.Since(st.UpdatedAt) > time.Minute {
		u.line("  " + u.paint(ansiWarn, "!") + " " + u.dim("this status is "+ago(st.UpdatedAt)+" old: the agent may be stopped (systemctl status exorails-connect)"))
		u.line("")
	}
	if !st.Connected {
		os.Exit(1)
	}
	return nil
}
