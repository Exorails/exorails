package browserd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// DockerRuntime launches one hardened Chromium container per active browser
// profile on an --internal, enable_icc=false Docker bridge network.
type DockerRuntime struct {
	Image       string // default "exorails-browser:dev"
	NetworkName string // default "exorails-browser-net"
	MemoryLimit string // default "1536m"
	CPULimit    string // default "1.5"
	PIDsLimit   string // default "256"
	ShmSize     string // default "256m"
	ContainerUID int   // default 10001
	ContainerGID int   // default 10001

	mu        sync.Mutex
	bridgeIP  string
}

func (r *DockerRuntime) defaults() {
	if r.Image == "" {
		r.Image = "exorails-browser:dev"
	}
	if r.NetworkName == "" {
		r.NetworkName = "exorails-browser-net"
	}
	if r.MemoryLimit == "" {
		r.MemoryLimit = "1536m"
	}
	if r.CPULimit == "" {
		r.CPULimit = "1.5"
	}
	if r.PIDsLimit == "" {
		r.PIDsLimit = "256"
	}
	if r.ShmSize == "" {
		r.ShmSize = "256m"
	}
	if r.ContainerUID == 0 {
		if uid := os.Getuid(); uid > 0 {
			r.ContainerUID = uid
		} else {
			r.ContainerUID = 10001
		}
	}
	if r.ContainerGID == 0 {
		if gid := os.Getgid(); gid > 0 {
			r.ContainerGID = gid
		} else {
			r.ContainerGID = 10001
		}
	}
}

func runDocker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w (%s)", strings.Join(args[:min(2, len(args))], " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// BridgeIP ensures the isolated --internal enable_icc=false network exists and
// returns its host gateway IP where browserd binds the egress proxy.
func (r *DockerRuntime) BridgeIP(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.defaults()
	if r.bridgeIP != "" {
		return r.bridgeIP, nil
	}
	gw, err := runDocker(ctx, "network", "inspect", r.NetworkName, "--format", "{{(index .IPAM.Config 0).Gateway}}")
	if err != nil || gw == "" {
		// Create internal-only network with inter-container communication disabled.
		if _, cerr := runDocker(ctx, "network", "create",
			"--driver", "bridge",
			"--internal",
			"-o", "com.docker.network.bridge.enable_icc=false",
			r.NetworkName,
		); cerr != nil {
			return "", cerr
		}
		gw, err = runDocker(ctx, "network", "inspect", r.NetworkName, "--format", "{{(index .IPAM.Config 0).Gateway}}")
		if err != nil || gw == "" {
			return "", fmt.Errorf("could not determine gateway IP for %s: %w", r.NetworkName, err)
		}
	}
	r.bridgeIP = gw
	return gw, nil
}

func (r *DockerRuntime) Start(ctx context.Context, spec StartSpec) (*Instance, error) {
	r.defaults()
	if _, err := r.BridgeIP(ctx); err != nil {
		return nil, err
	}
	// Make profile directory writable by container UID 10001.
	// When browserd runs unprivileged (e.g. dev on micro-01), chown to 10001 may
	// not be permitted, so we use 0777 on the per-session private dir inside a
	// 0700 parent owned by browserd; in prod (root/CAP_CHOWN) chown succeeds.
	if err := os.MkdirAll(spec.ProfileDir, 0o700); err != nil {
		return nil, err
	}
	if err := chownRecursive(spec.ProfileDir, r.ContainerUID, r.ContainerGID); err != nil {
		_ = chmodRecursive(spec.ProfileDir)
	}

	w, h := spec.Width, spec.Height
	if w <= 0 {
		w = 1280
	}
	if h <= 0 {
		h = 800
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("exo-br-%s-%s", sanitizeName(spec.ProfileID), hex.EncodeToString(rnd[:]))

	args := []string{
		"run", "-d",
		"--name", name,
		"--label", "exorails.browser=true",
		"--label", "exorails.profile=" + spec.ProfileID,
		"--network", r.NetworkName,
		"--user", fmt.Sprintf("%d:%d", r.ContainerUID, r.ContainerGID),
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges:true",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=256m",
		"--shm-size", r.ShmSize,
		"--memory", r.MemoryLimit,
		"--cpus", r.CPULimit,
		"--pids-limit", r.PIDsLimit,
		"-v", spec.ProfileDir + ":/profile:rw",
		"-e", fmt.Sprintf("BROWSER_WIDTH=%d", w),
		"-e", fmt.Sprintf("BROWSER_HEIGHT=%d", h),
		"-e", "BROWSER_PROXY_URL=" + spec.ProxyURL,
	}
	if spec.VNCPass != "" {
		args = append(args, "-e", "BROWSER_VNC_PASS="+spec.VNCPass)
	}
	args = append(args, r.Image)

	cid, err := runDocker(ctx, args...)
	if err != nil {
		return nil, err
	}
	cleanupOnErr := func() {
		_, _ = runDocker(context.Background(), "rm", "-f", cid)
	}

	ip, err := runDocker(ctx, "inspect", cid, "--format", fmt.Sprintf("{{(index .NetworkSettings.Networks %q).IPAddress}}", r.NetworkName))
	if err != nil || ip == "" {
		cleanupOnErr()
		return nil, fmt.Errorf("could not inspect container IP: %w", err)
	}

	cdpAddr := net.JoinHostPort(ip, "9223")
	vncAddr := net.JoinHostPort(ip, "5900")
	if err := waitTCP(ctx, cdpAddr, 20*time.Second); err != nil {
		logs, _ := runDocker(context.Background(), "logs", "--tail", "30", cid)
		cleanupOnErr()
		return nil, fmt.Errorf("chromium CDP did not become ready on %s: %w (logs: %s)", cdpAddr, err, logs)
	}
	if err := waitTCP(ctx, vncAddr, 10*time.Second); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("x11vnc did not become ready on %s: %w", vncAddr, err)
	}

	drv := NewCDPDriver(cdpAddr)
	// Wait until /json/list returns at least one page target.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if pages, err := drv.pageTargets(ctx); err == nil && len(pages) > 0 {
			break
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			cleanupOnErr()
			return nil, ctx.Err()
		}
	}

	return &Instance{
		ID:          cid,
		ContainerIP: ip,
		CDPAddr:     cdpAddr,
		VNCAddr:     vncAddr,
		Driver:      drv,
	}, nil
}

func (r *DockerRuntime) Stop(ctx context.Context, inst *Instance) error {
	if inst == nil || inst.ID == "" {
		return nil
	}
	// Try clean CDP Browser.close first so Cookies and Sessions flush safely.
	if inst.Driver != nil {
		cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		_ = inst.Driver.CloseBrowser(cctx)
		cancel()
		_ = inst.Driver.Close()
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_, _ = runDocker(stopCtx, "stop", "-t", "8", inst.ID)
	_, err := runDocker(stopCtx, "rm", "-f", inst.ID)
	return err
}

func waitTCP(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fmt.Errorf("timeout waiting for %s", addr)
}

func sanitizeName(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
		if b.Len() >= 20 {
			break
		}
	}
	if b.Len() == 0 {
		return "p"
	}
	return strings.ToLower(b.String())
}

func chownRecursive(root string, uid, gid int) error {
	if err := os.Chown(root, uid, gid); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := root + "/" + e.Name()
		if e.IsDir() {
			if err := chownRecursive(p, uid, gid); err != nil {
				return err
			}
		} else {
			_ = os.Chown(p, uid, gid)
		}
	}
	return nil
}

func chmodRecursive(root string) error {
	_ = os.Chmod(root, 0o777)
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := root + "/" + e.Name()
		if e.IsDir() {
			_ = chmodRecursive(p)
		} else {
			_ = os.Chmod(p, 0o666)
		}
	}
	return nil
}
