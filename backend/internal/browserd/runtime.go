package browserd

import "context"

// StartSpec describes one isolated browser sandbox to launch.
type StartSpec struct {
	ProfileID  string
	ProfileDir string // host directory holding decrypted profile (owned by 10001:10001)
	ProxyURL   string // mandatory egress proxy reachable from the sandbox
	VNCPass    string // per-session VNC password (optional defense-in-depth)
	Width      int
	Height     int
}

// Instance is one running browser sandbox.
type Instance struct {
	ID          string // container ID or VM ID
	ContainerIP string // isolated bridge IP (unforgeable source IP for egress proxy)
	CDPAddr     string // host:port reachable by browserd only
	VNCAddr     string // host:port reachable by browserd only
	Driver      Driver
}

// Runtime starts and stops isolated browser sandboxes.
// v1 uses hardened rootless Docker containers; v2 can implement Firecracker/Kata
// behind the exact same interface without changing Manager or Control API.
type Runtime interface {
	BridgeIP(ctx context.Context) (string, error)
	Start(ctx context.Context, spec StartSpec) (*Instance, error)
	Stop(ctx context.Context, inst *Instance) error
}
