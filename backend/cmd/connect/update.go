package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Exorails/exorails/backend/internal/connect"
)

// maxBinary bounds a downloaded agent.
const maxBinary = 128 << 20

// cmdUpdate replaces the installed agent with the build the control plane
// serves, when it differs. Run as root by exorails-connect-update.timer
// (hourly): the service itself runs unprivileged and cannot write its own
// binary. The download is checked against the published SHA-256 and must
// run (`version`) before it replaces anything; the previous binary is kept
// as <binary>.prev and put back if the restarted service keeps failing.
func cmdUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	cfgPath := fs.String("config", connect.SystemConfigPath, "enrollment file (for the API address)")
	api := fs.String("api", "", "API address (default: the enrollment's, else "+defaultAPI+")")
	unit := fs.String("unit", "exorails-connect", "systemd unit to restart after an update (empty: none)")
	check := fs.Bool("check", false, "only say whether an update is available")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return errors.New("self-update supports Linux")
	}
	base := strings.TrimRight(*api, "/")
	if base == "" {
		if cfg, err := connect.LoadAgentConfig(*cfgPath); err == nil && cfg.APIURL != "" {
			base = strings.TrimRight(cfg.APIURL, "/")
		} else {
			base = defaultAPI
		}
	}
	if u, err := url.Parse(base); err != nil || u.Scheme != "https" || u.Host == "" {
		if !(err == nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")) {
			return fmt.Errorf("the API address must be https: %q", base)
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	name := "exorails-connect-linux-" + runtime.GOARCH
	dist := base + "/connect/dist/" + name

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 5 * time.Minute}

	want, err := fetchSum(ctx, client, dist+".sha256")
	if err != nil {
		return err
	}
	have, err := fileSum(self)
	if err != nil {
		return err
	}
	if have == want {
		fmt.Printf("exorails-connect %s is up to date\n", version)
		return nil
	}
	if *check {
		fmt.Printf("an update is available (installed %s…, published %s…)\n", have[:12], want[:12])
		return nil
	}

	dir := filepath.Dir(self)
	tmp, err := os.CreateTemp(dir, ".exorails-connect.new-*")
	if err != nil {
		return fmt.Errorf("staging next to %s (run as root): %w", self, err)
	}
	staged := tmp.Name()
	defer os.Remove(staged)
	if err := download(ctx, client, dist, tmp, want); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		return err
	}
	// It must start before it replaces anything.
	out, err := exec.CommandContext(ctx, staged, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("the downloaded agent does not run: %v: %s", err, strings.TrimSpace(string(out)))
	}
	next := strings.TrimSpace(string(out))

	prev := self + ".prev"
	if err := copyFile(self, prev); err != nil {
		return fmt.Errorf("keeping the current agent: %w", err)
	}
	if err := os.Rename(staged, self); err != nil {
		return err
	}
	fmt.Printf("updated: %s\n", next)
	if *unit == "" || !unitActive(ctx, *unit) {
		return nil
	}
	return restartOrRollBack(ctx, *unit, self, prev)
}

// restartOrRollBack restarts the unit and watches it: when it keeps
// restarting (the new build fails), the previous binary goes back.
func restartOrRollBack(ctx context.Context, unit, self, prev string) error {
	before := restarts(ctx, unit)
	if err := exec.CommandContext(ctx, "systemctl", "restart", unit).Run(); err != nil {
		return fmt.Errorf("restarting %s: %w", unit, err)
	}
	time.Sleep(20 * time.Second)
	if unitActive(ctx, unit) && restarts(ctx, unit) == before {
		fmt.Printf("%s restarted\n", unit)
		return nil
	}
	if err := os.Rename(prev, self); err != nil {
		return fmt.Errorf("the new agent fails and the previous one could not be put back: %w", err)
	}
	_ = exec.CommandContext(ctx, "systemctl", "restart", unit).Run()
	return errors.New("the new agent kept failing: the previous one is back")
}

func unitActive(ctx context.Context, unit string) bool {
	return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run() == nil
}

func restarts(ctx context.Context, unit string) int {
	out, err := exec.CommandContext(ctx, "systemctl", "show", "-p", "NRestarts", "--value", unit).Output()
	if err != nil {
		return -1
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// fetchSum reads a "<sha256>  <name>" file.
func fetchSum(ctx context.Context, c *http.Client, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "exorails-connect/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	sum := strings.ToLower(strings.Fields(string(b) + " x")[0])
	if len(sum) != 64 {
		return "", fmt.Errorf("%s: not a sha256", u)
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", fmt.Errorf("%s: not a sha256", u)
	}
	return sum, nil
}

// download writes u to w, checking its SHA-256 against want.
func download(ctx context.Context, c *http.Client, u string, w io.Writer, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "exorails-connect/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", u, resp.Status)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(resp.Body, maxBinary+1))
	if err != nil {
		return err
	}
	if n > maxBinary {
		return errors.New("the published agent is too large")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("checksum mismatch (got %s…, want %s…)", got[:12], want[:12])
	}
	return nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
