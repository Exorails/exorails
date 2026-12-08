package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/upstream"
)

// pool keeps one upstream session per (server, endpoint) with idle expiry.
// Credentials are resolved per request by the injector, so a session can
// outlive a secret rotation.
type pool struct {
	dialer  *upstream.Dialer
	idle    time.Duration
	mu      sync.Mutex
	entries map[string]*poolEntry
	sem     map[string]chan struct{}
}

type poolEntry struct {
	mu       sync.Mutex
	conn     *upstream.Conn
	lastUsed time.Time
	broken   bool
}

func newPool(d *upstream.Dialer, idle time.Duration) *pool {
	return &pool{dialer: d, idle: idle, entries: map[string]*poolEntry{}, sem: map[string]chan struct{}{}}
}

// poolKey names the session of a server; a personal server keeps one
// session per person's grant, since the credentials a session injects are
// the ones it was dialed with.
func poolKey(ts *model.ToolServer, grant *model.OAuthGrant) string {
	h := sha256.Sum256([]byte(ts.ID + "|" + ts.URL + "|" + ts.Transport))
	key := hex.EncodeToString(h[:8])
	if ts.Personal() && grant != nil {
		key += "|" + grant.ID
	}
	return key
}

// acquire returns a live session, dialing if needed, and a release func.
func (p *pool) acquire(ctx context.Context, key string, spec upstream.Spec) (*upstream.Conn, func(bool), error) {
	p.mu.Lock()
	e, ok := p.entries[key]
	if !ok {
		e = &poolEntry{}
		p.entries[key] = e
	}
	sem, ok := p.sem[key]
	if !ok {
		sem = make(chan struct{}, 32)
		p.sem[key] = sem
	}
	p.mu.Unlock()

	// Bound concurrency per upstream.
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}

	e.mu.Lock()
	if e.conn == nil || e.broken {
		if e.conn != nil {
			_ = e.conn.Close()
		}
		conn, err := p.dialer.Dial(ctx, spec)
		if err != nil {
			e.conn, e.broken = nil, false
			e.mu.Unlock()
			<-sem
			return nil, nil, err
		}
		e.conn, e.broken = conn, false
	}
	e.lastUsed = time.Now()
	conn := e.conn
	e.mu.Unlock()

	release := func(failed bool) {
		if failed {
			e.mu.Lock()
			if e.conn == conn {
				e.broken = true
			}
			e.mu.Unlock()
		}
		<-sem
	}
	return conn, release, nil
}

// reap closes idle sessions; run periodically.
func (p *pool) reap() int {
	cutoff := time.Now().Add(-p.idle)
	var victims []*poolEntry
	p.mu.Lock()
	for k, e := range p.entries {
		e.mu.Lock()
		if e.conn != nil && e.lastUsed.Before(cutoff) {
			victims = append(victims, e)
			delete(p.entries, k)
		}
		e.mu.Unlock()
	}
	p.mu.Unlock()
	for _, e := range victims {
		e.mu.Lock()
		if e.conn != nil {
			_ = e.conn.Close()
			e.conn = nil
		}
		e.mu.Unlock()
	}
	return len(victims)
}

func (p *pool) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// closeAll shuts every session down (process exit).
func (p *pool) closeAll() {
	p.mu.Lock()
	entries := p.entries
	p.entries = map[string]*poolEntry{}
	p.mu.Unlock()
	for _, e := range entries {
		e.mu.Lock()
		if e.conn != nil {
			_ = e.conn.Close()
		}
		e.mu.Unlock()
	}
}
