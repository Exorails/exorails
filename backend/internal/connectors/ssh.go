package connectors

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(sshConnector{}) }

type sshConnector struct{}

func (sshConnector) Spec() Spec {
	return Spec{
		Type: "ssh", Name: "SSH", SecretKind: "credentials",
		Description: "Run commands and read files on a server over SSH, with a command allow-list. The gateway holds the key; the agent never sees it.",
		SecretLabel: "Private key or password", SecretHint: "-----BEGIN OPENSSH PRIVATE KEY----- … (or a password)", //gitleaks:allow
		SecretParts: []Field{
			{Key: "privateKey", Label: "Private key", Type: "textarea", Placeholder: "-----BEGIN OPENSSH PRIVATE KEY-----\n…\n-----END OPENSSH PRIVATE KEY-----", Hint: "The whole key, including its BEGIN and END lines. OpenSSH or PEM (RSA, ECDSA, Ed25519)."}, //gitleaks:allow
			{Key: "passphrase", Label: "Key passphrase", Type: "password", Hint: "Only if the key is encrypted. Stored in the vault with the key."},
			{Key: "password", Label: "Password", Type: "password", Hint: "Instead of a key, when the server accepts password authentication."},
		},
		Fields: []Field{
			{Key: "host", Label: "Host", Type: "text", Placeholder: "server.example.com", Required: true},
			{Key: "port", Label: "Port", Type: "number", Default: 22},
			{Key: "user", Label: "User", Type: "text", Placeholder: "deploy", Required: true},
			{Key: "allowedCommands", Label: "Allowed commands", Type: "textarea", Placeholder: "ls\ncat\ngit\ndocker\nsystemctl", Hint: "One command name per line. Empty = any command except a short deny-list of destructive ones."},
			{Key: "timeoutSeconds", Label: "Command timeout (s)", Type: "number", Default: 30, Hint: "Max 300."},
		},
		Docs: "/docs/connectors#ssh",
	}
}

func (sshConnector) Validate(cfg Config) (Config, error) {
	host := strings.ToLower(cfg.str("host", ""))
	if host == "" {
		return nil, errors.New("host is required")
	}
	if strings.ContainsAny(host, " /@") {
		return nil, errors.New("host must be a hostname or IP address")
	}
	user := cfg.str("user", "")
	if user == "" {
		return nil, errors.New("user is required")
	}
	out := Config{
		"host":            host,
		"port":            cfg.integer("port", 22, 1, 65535),
		"user":            user,
		"allowedCommands": cfg.list("allowedCommands"),
		"timeoutSeconds":  cfg.integer("timeoutSeconds", 30, 1, 300),
	}
	if fp, ok := cfg["hostKeyFingerprint"].(string); ok && fp != "" {
		out["hostKeyFingerprint"] = fp
	}
	return out, nil
}

func (sshConnector) Tools(cfg Config) []model.ToolSnapshot {
	allow := cfg.list("allowedCommands")
	desc := "Run a shell command on the server and return its output and exit code. "
	if len(allow) > 0 {
		desc += "Only these commands are allowed: " + strings.Join(allow, ", ") + "."
	} else {
		desc += "Destructive commands (rm -rf on system paths, mkfs, dd, shutdown…) are refused."
	}
	return []model.ToolSnapshot{
		tool("run", "Run a command", desc, `{"type":"object","properties":{"command":{"type":"string"},"timeoutSeconds":{"type":"integer"}},"required":["command"]}`, false, len(allow) == 0),
		tool("read_file", "Read a file", "Return the content of a text file (bounded to maxBytes, default 64 KB).", `{"type":"object","properties":{"path":{"type":"string"},"maxBytes":{"type":"integer"}},"required":["path"]}`, true, false),
		tool("list_files", "List a directory", "List a directory with sizes and dates (ls -la).", `{"type":"object","properties":{"path":{"type":"string","description":"Default: home directory"}}}`, true, false),
		tool("system_info", "System information", "Kernel, uptime, load, memory and disk usage of the server.", `{"type":"object","properties":{}}`, true, false),
	}
}

var sshDeny = regexp.MustCompile(`(?i)(\brm\s+(-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r)[a-z]*\s+(/|/\*|~|\$HOME|/etc|/var|/usr|/boot|/home)(\s|$)|\bmkfs\b|\bdd\s+if=|\bshutdown\b|\breboot\b|\bhalt\b|\bpoweroff\b|:\(\)\s*\{|>\s*/dev/sd|\bchmod\s+-R\s+777\s+/|\bcryptsetup\b|\bfdisk\b|\bparted\b|\bwipefs\b)`)

type sshSession struct {
	client *ssh.Client
	cfg    Config
	facts  map[string]any
	mu     sync.Mutex
}

type sshSecret struct {
	PrivateKey string `json:"privateKey"`
	Passphrase string `json:"passphrase"`
	Password   string `json:"password"`
}

func parseSSHSecret(secret []byte) sshSecret {
	raw := strings.TrimSpace(string(secret))
	var s sshSecret
	if strings.HasPrefix(raw, "{") && json.Unmarshal([]byte(raw), &s) == nil {
		s.PrivateKey = repairPEM(s.PrivateKey)
		return s
	}
	if strings.Contains(raw, "-----BEGIN") {
		return sshSecret{PrivateKey: repairPEM(raw)}
	}
	return sshSecret{Password: raw}
}

// pemBody matches a PEM whose line breaks were lost, which is what a browser
// does to a key pasted into a single-line field.
var pemBody = regexp.MustCompile(`(?s)^-----BEGIN ([A-Z0-9 ]+)-----(.*?)-----END ([A-Z0-9 ]+)-----$`)

// repairPEM puts the line breaks back when a key arrives as one long line.
// Pasting a key through a form or a shell mangles it often enough that
// refusing to read it is worse than rebuilding it: the content is intact,
// only the wrapping is gone. A key that already has line breaks is returned
// untouched.
func repairPEM(key string) string {
	k := strings.TrimSpace(key)
	if k == "" || strings.Contains(strings.TrimSuffix(k, "\n"), "\n") {
		return key
	}
	m := pemBody.FindStringSubmatch(k)
	if m == nil || m[1] != m[3] {
		return key
	}
	body := strings.Join(strings.Fields(m[2]), "")
	var b strings.Builder
	b.WriteString("-----BEGIN " + m[1] + "-----\n")
	for i := 0; i < len(body); i += 70 {
		b.WriteString(body[i:min(i+70, len(body))] + "\n")
	}
	b.WriteString("-----END " + m[3] + "-----\n")
	return b.String()
}

func (sshConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	host := cfg.str("host", "")
	port := cfg.integer("port", 22, 1, 65535)
	if ip := net.ParseIP(host); ip != nil {
		if _, err := g.ValidateURL("https://" + net.JoinHostPort(host, "1")); err != nil {
			return nil, err
		}
	} else if _, err := g.ValidateURL("https://" + host); err != nil {
		return nil, err
	}
	sec := parseSSHSecret(secret)
	var auth []ssh.AuthMethod
	if sec.PrivateKey != "" {
		var signer ssh.Signer
		var err error
		if sec.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(sec.PrivateKey), []byte(sec.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(sec.PrivateKey))
		}
		if err != nil {
			return nil, errors.New("private key could not be parsed (OpenSSH, PEM RSA/ECDSA/Ed25519; add the passphrase if it is encrypted)")
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if sec.Password != "" {
		auth = append(auth, ssh.Password(sec.Password))
	}
	if len(auth) == 0 {
		return nil, errors.New("a private key or a password is required")
	}
	expected, _ := cfg["hostKeyFingerprint"].(string)
	facts := map[string]any{}
	hostKey := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		facts["hostKeyFingerprint"] = fp
		facts["hostKeyType"] = key.Type()
		if expected != "" && expected != fp {
			return fmt.Errorf("host key changed: expected %s, got %s (remove and re-add the server if this is expected)", expected, fp)
		}
		return nil
	}
	conf := &ssh.ClientConfig{User: cfg.str("user", ""), Auth: auth, HostKeyCallback: hostKey, Timeout: 10 * time.Second, ClientVersion: "SSH-2.0-Exorails"}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	conn, err := g.DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, errors.New("connection failed: " + sanitizeSSHErr(err))
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, conf)
	if err != nil {
		conn.Close()
		return nil, errors.New(sanitizeSSHErr(err))
	}
	client := ssh.NewClient(c, chans, reqs)
	s := &sshSession{client: client, cfg: cfg, facts: facts}
	go s.keepalive()
	return s, nil
}

func (s *sshSession) keepalive() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		if _, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
			return
		}
	}
}

func (s *sshSession) Facts() map[string]any { return s.facts }

func (s *sshSession) Ping(ctx context.Context) error {
	_, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil)
	return err
}

func (s *sshSession) Close() error { return s.client.Close() }

func (s *sshSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	switch name {
	case "run":
		cmd := strings.TrimSpace(a.str("command"))
		if cmd == "" {
			return errResult("command is required"), nil
		}
		if err := s.allowed(cmd); err != nil {
			return errResult("%v", err), nil
		}
		timeout := time.Duration(a.integer("timeoutSeconds", s.cfg.integer("timeoutSeconds", 30, 1, 300), 1, 300)) * time.Second
		return s.exec(ctx, cmd, timeout, MaxOutput)
	case "read_file":
		path := strings.TrimSpace(a.str("path"))
		if path == "" {
			return errResult("path is required"), nil
		}
		max := a.integer("maxBytes", 64<<10, 1, MaxOutput)
		return s.exec(ctx, fmt.Sprintf("head -c %d -- %s", max, shellQuote(path)), 30*time.Second, max+256)
	case "list_files":
		path := strings.TrimSpace(a.str("path"))
		if path == "" {
			path = "."
		}
		return s.exec(ctx, "ls -la -- "+shellQuote(path), 30*time.Second, MaxOutput)
	case "system_info":
		return s.exec(ctx, "uname -a; echo; uptime; echo; (free -m 2>/dev/null || vm_stat); echo; df -h 2>/dev/null | head -20", 30*time.Second, MaxOutput)
	}
	return nil, ErrUnknownTool
}

// shellTricks are the constructs that run a command without one of the
// separators the allow-list splits on: command substitution, redirection,
// backgrounding, subshells. Reading the first word of each stage is a lie
// in their presence — `echo $(rm -rf /home)` names echo and runs rm.
var shellTricks = regexp.MustCompile("[$`><&(){}]")

// allowed applies the allow-list (first word of the command and of every
// pipeline stage) and, in every case, the destructive deny-list. An
// allow-list is what the customer is told confines the agent, so it refuses
// anything it cannot read honestly rather than approving the first word.
func (s *sshSession) allowed(cmd string) error {
	if sshDeny.MatchString(cmd) {
		return errors.New("refused: destructive command pattern")
	}
	allow := s.cfg.list("allowedCommands")
	if len(allow) == 0 {
		return nil
	}
	// `&&` is a separator the checks below split on and read both sides of;
	// a lone `&` backgrounds a command and hides it. Take the pairs out
	// before looking for the constructs that cannot be read.
	if m := shellTricks.FindString(strings.ReplaceAll(cmd, "&&", "")); m != "" {
		return fmt.Errorf("refused: %q makes the command run something the allow-list cannot see (substitution, redirection or backgrounding). Use a plain command, or remove the allow-list to accept a shell", m)
	}
	set := map[string]bool{}
	for _, a := range allow {
		set[strings.ToLower(a)] = true
	}
	for _, stage := range regexp.MustCompile(`\|\|?|&&|;|\n`).Split(cmd, -1) {
		stage = strings.TrimSpace(stage)
		if stage == "" {
			continue
		}
		f := strings.Fields(stage)
		name := strings.ToLower(f[0])
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if name == "sudo" && len(f) > 1 {
			if !set["sudo"] {
				return errors.New("refused: sudo is not in the allowed commands")
			}
			name = strings.ToLower(f[1])
		}
		if !set[name] {
			return fmt.Errorf("refused: %s is not in the allowed commands (%s)", name, strings.Join(allow, ", "))
		}
	}
	return nil
}

func (s *sshSession) exec(ctx context.Context, cmd string, timeout time.Duration, maxOut int) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.client.NewSession()
	if err != nil {
		return nil, errors.New("ssh session: " + sanitizeSSHErr(err))
	}
	defer sess.Close()
	var out limitedBuffer
	out.max = maxOut
	sess.Stdout = &out
	sess.Stderr = &out
	if err := sess.Start(cmd); err != nil {
		return errResult("%s", sanitizeSSHErr(err)), nil
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err = <-done:
	case <-time.After(timeout):
		_ = sess.Signal(ssh.SIGKILL)
		return errResult("command timed out after %s\n%s", timeout, out.String()), nil
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		return nil, ctx.Err()
	}
	code := 0
	if err != nil {
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitStatus()
		} else {
			return errResult("%s", sanitizeSSHErr(err)), nil
		}
	}
	text := out.String()
	if out.truncated {
		text += "\n… output truncated"
	}
	if code != 0 {
		return &Result{Text: fmt.Sprintf("exit code %d\n%s", code, text), IsError: true}, nil
	}
	return &Result{Text: text}, nil
}

// limitedBuffer caps the captured output. It is written by two goroutines
// (the ssh library copies stdout and stderr separately), so it is guarded.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - b.buf.Len()
	if room <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		b.truncated = true
		b.buf.Write(p[:room])
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var _ io.Writer = (*limitedBuffer)(nil)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sanitizeSSHErr(err error) string {
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "unable to authenticate"), strings.Contains(lower, "no supported methods"):
		return "authentication failed (check the user, the key or the password, and that the key is authorized on the server)"
	case strings.Contains(lower, "host key"):
		return msg
	case strings.Contains(lower, "i/o timeout"), strings.Contains(lower, "connection refused"), strings.Contains(lower, "no route"), strings.Contains(lower, "no such host"):
		return "the server could not be reached on that host and port (check the firewall and allow the gateway's address)"
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}
