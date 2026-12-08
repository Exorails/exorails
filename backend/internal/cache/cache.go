// Package cache wraps the Redis client used for hot-path caches, rate limits,
// usage counters and cross-replica invalidation.
package cache

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// InvalidateChannel carries invalidation messages between replicas.
const InvalidateChannel = "exorails:invalidate"

// Connect opens a Redis client from a redis:// URL and pings it.
func Connect(ctx context.Context, url string) (*redis.Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("cache: parse url: %w", err)
	}
	opt.DialTimeout = 5 * time.Second
	opt.ReadTimeout = 2 * time.Second
	opt.WriteTimeout = 2 * time.Second
	opt.PoolSize = 64
	c := redis.NewClient(opt)
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Ping(pingCtx).Err(); err != nil {
		return nil, fmt.Errorf("cache: ping: %w", err)
	}
	return c, nil
}

// fixedWindow is INCR + EXPIRE on first hit, atomically.
var fixedWindow = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
return n
`)

// Allow implements a fixed-window limiter: at most limit hits per window for
// key. It fails open when Redis is unavailable so an outage never blocks
// customers; the error is returned for logging.
func Allow(ctx context.Context, c *redis.Client, key string, limit int64, window time.Duration) (bool, error) {
	n, err := fixedWindow.Run(ctx, c, []string{"rl:" + key}, window.Milliseconds()).Int64()
	if err != nil {
		return true, err
	}
	return n <= limit, nil
}

// Publish sends an invalidation message (e.g. "env:<id>" or "token:<hash>").
func Publish(ctx context.Context, c *redis.Client, msg string) error {
	return c.Publish(ctx, InvalidateChannel, msg).Err()
}

// Subscribe delivers invalidation messages to fn until ctx ends.
func Subscribe(ctx context.Context, c *redis.Client, fn func(msg string)) {
	sub := c.Subscribe(ctx, InvalidateChannel)
	defer sub.Close()
	ch := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-ch:
			if !ok {
				return
			}
			fn(m.Payload)
		}
	}
}

// UsageKey is the monthly call counter of an org.
func UsageKey(orgID, period string) string { return "usage:" + orgID + ":" + period }

// Period returns the yyyymm period label for a time.
func Period(t time.Time) string { return t.UTC().Format("200601") }
