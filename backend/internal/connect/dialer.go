package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Errors a RelayDialer returns; the gateway maps them to customer-facing
// messages without leaking addresses.
var (
	ErrMachineOffline = errors.New("machine offline")
	ErrRouteDenied    = errors.New("route not allowed for this environment")
	ErrRelayAuth      = errors.New("relay authentication failed")
	ErrRelayDown      = errors.New("private network relay unreachable")
)

// RelayDialer opens TCP connections to a machine's routes through the relay.
// It satisfies the connectors' Dialer contract (DialContext, Transport,
// CheckRedirect, ValidateURL) so a connector needs no code change to reach a
// private host: private addresses are the whole point, so ValidateURL only
// checks the shape of the URL.
type RelayDialer struct {
	base      string
	secret    string
	machineID string
	envID     string
	client    *http.Client
}

// NewRelayDialer targets the relay at internalURL (ws://exorails-relay:4200)
// on behalf of environment envID for machine machineID.
func NewRelayDialer(internalURL, secret, machineID, envID string) *RelayDialer {
	return &RelayDialer{
		base: strings.TrimRight(internalURL, "/"), secret: secret, machineID: machineID, envID: envID,
		client: &http.Client{Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			MaxIdleConns:        16,
			IdleConnTimeout:     60 * time.Second,
		}},
	}
}

// MachineID is the machine this dialer goes through.
func (d *RelayDialer) MachineID() string { return d.machineID }

func (d *RelayDialer) dialURL(target string) string {
	q := url.Values{"machine": {d.machineID}, "env": {d.envID}, "target": {target}}
	return d.base + DialPath + "?" + q.Encode()
}

// DialContext opens a stream to addr (host:port) through the machine. The
// returned net.Conn lives until closed; deadlines are honoured.
func (d *RelayDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("connect: network %q is not supported", network)
	}
	target, err := NormalizeTarget(addr)
	if err != nil {
		return nil, err
	}
	// The context only bounds the handshake; the connection outlives it.
	hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set(SecretHeader, d.secret)
	ws, resp, err := websocket.Dial(hctx, d.dialURL(target), &websocket.DialOptions{HTTPHeader: h, HTTPClient: d.client, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		if resp != nil {
			return nil, dialError(resp)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrRelayDown
	}
	ws.SetReadLimit(maxFrame)
	return websocket.NetConn(context.Background(), ws, websocket.MessageBinary), nil
}

// dialError maps the relay's refusal to a stable error.
func dialError(resp *http.Response) error {
	msg := ""
	if resp.Body != nil {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		var j struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &j) == nil {
			msg = j.Error
		}
	}
	switch resp.StatusCode {
	case http.StatusServiceUnavailable:
		return ErrMachineOffline
	case http.StatusForbidden:
		return ErrRouteDenied
	case http.StatusUnauthorized:
		return ErrRelayAuth
	case http.StatusTooManyRequests:
		return errors.New("too many open connections on the machine")
	case http.StatusBadGateway:
		if msg == "" {
			msg = "agent refused the connection"
		}
		return errors.New(msg)
	}
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return fmt.Errorf("relay: %s", msg)
}

// Transport builds an http.Transport whose connections go through the
// machine. TLS to the private target is end to end.
func (d *RelayDialer) Transport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           d.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// CheckRedirect keeps redirects on the same host (a route is one host:port)
// and caps the chain.
func (d *RelayDialer) CheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if _, err := d.ValidateURL(req.URL.String()); err != nil {
		return err
	}
	if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		return errors.New("redirect leaves the machine route")
	}
	return nil
}

// ValidateURL accepts any http(s) URL with a host and no embedded
// credentials; reachability is decided by the routes, not by address class.
func (d *RelayDialer) ValidateURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("invalid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("URL must use http or https")
	}
	if u.User != nil {
		return nil, errors.New("URL must not embed credentials")
	}
	if u.Hostname() == "" {
		return nil, errors.New("URL has no host")
	}
	return u, nil
}
