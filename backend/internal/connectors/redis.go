package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/model"
)

func init() { register(redisConnector{}) }

type redisConnector struct{}

func (redisConnector) Spec() Spec {
	return Spec{
		Type: "redis", Name: "Redis", SecretKind: "url",
		Description: "Read keys, scan, inspect hashes and lists, run allow-listed commands on your Redis or Valkey. Paste the URL; the gateway connects for you.",
		SecretLabel: "Redis URL", SecretHint: "rediss://default:password@host:6379/0",
		Fields: []Field{
			{Key: "readOnly", Label: "Read-only", Type: "boolean", Default: true, Hint: "Only reading commands. Turn off to expose set, del and other write commands."},
			{Key: "maxItems", Label: "Item limit", Type: "number", Default: 200, Hint: "Elements returned per scan or range (max 2000)."},
		},
		Docs: "/docs/connectors#redis",
	}
}

func (redisConnector) Validate(cfg Config) (Config, error) {
	out := Config{"readOnly": cfg.ReadOnly(), "maxItems": cfg.integer("maxItems", 200, 1, 2000)}
	if v, ok := cfg["serverVersion"]; ok {
		out["serverVersion"] = v
	}
	return out, nil
}

var (
	redisReadCommands  = map[string]bool{"GET": true, "MGET": true, "EXISTS": true, "TYPE": true, "TTL": true, "PTTL": true, "STRLEN": true, "HGET": true, "HGETALL": true, "HKEYS": true, "HLEN": true, "HMGET": true, "HEXISTS": true, "LRANGE": true, "LLEN": true, "LINDEX": true, "SMEMBERS": true, "SISMEMBER": true, "SCARD": true, "SSCAN": true, "ZRANGE": true, "ZRANGEBYSCORE": true, "ZREVRANGE": true, "ZCARD": true, "ZSCORE": true, "ZRANK": true, "SCAN": true, "HSCAN": true, "ZSCAN": true, "DBSIZE": true, "INFO": true, "PING": true, "ECHO": true, "TIME": true, "OBJECT": true, "MEMORY": true, "XRANGE": true, "XREVRANGE": true, "XLEN": true, "XINFO": true, "GEOPOS": true, "GEODIST": true, "PFCOUNT": true, "GETRANGE": true, "BITCOUNT": true, "JSON.GET": true, "FT.SEARCH": true, "FT.INFO": true, "TS.RANGE": true, "TS.GET": true}
	redisWriteCommands = map[string]bool{"SET": true, "SETEX": true, "SETNX": true, "MSET": true, "DEL": true, "UNLINK": true, "EXPIRE": true, "PEXPIRE": true, "PERSIST": true, "INCR": true, "INCRBY": true, "DECR": true, "DECRBY": true, "APPEND": true, "HSET": true, "HDEL": true, "HINCRBY": true, "LPUSH": true, "RPUSH": true, "LPOP": true, "RPOP": true, "LSET": true, "LREM": true, "LTRIM": true, "SADD": true, "SREM": true, "ZADD": true, "ZREM": true, "ZINCRBY": true, "XADD": true, "XDEL": true, "XTRIM": true, "RENAME": true, "JSON.SET": true, "JSON.DEL": true, "PFADD": true, "GEOADD": true, "TS.ADD": true}
)

func (r redisConnector) Tools(cfg Config) []model.ToolSnapshot {
	ro := cfg.ReadOnly()
	tools := []model.ToolSnapshot{
		tool("get", "Get a key", "Return the value of a key (strings), or its contents for hashes, lists, sets and sorted sets (bounded by the item limit).", `{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`, true, false),
		tool("scan", "Scan keys", "Iterate keys matching a glob pattern with SCAN (never KEYS). Returns keys with their type and the next cursor.", `{"type":"object","properties":{"match":{"type":"string","description":"Glob pattern, e.g. user:*"},"count":{"type":"integer"},"cursor":{"type":"string","description":"Cursor from a previous call"},"type":{"type":"string","description":"Only keys of this type"}}}`, true, false),
		tool("info", "Server info", "Return INFO for a section (server, clients, memory, stats, replication, keyspace…).", `{"type":"object","properties":{"section":{"type":"string"}}}`, true, false),
		tool("command", "Run a command", "Run one allow-listed Redis command with its arguments, e.g. [\"HGET\", \"user:1\", \"name\"]. "+map[bool]string{true: "Read-only commands only.", false: "Reading and writing commands; FLUSH, CONFIG, EVAL and administrative commands are never allowed."}[ro], `{"type":"object","properties":{"args":{"type":"array","items":{"type":"string"},"description":"Command name followed by its arguments"}},"required":["args"]}`, ro, !ro),
	}
	if !ro {
		tools = append(tools,
			tool("set", "Set a key", "Set a string value, with an optional TTL in seconds.", `{"type":"object","properties":{"key":{"type":"string"},"value":{"type":"string"},"ttlSeconds":{"type":"integer"}},"required":["key","value"]}`, false, false),
			tool("del", "Delete keys", "Delete one or more keys. Irreversible.", `{"type":"object","properties":{"keys":{"type":"array","items":{"type":"string"}}},"required":["keys"]}`, false, true),
		)
	}
	return tools
}

type redisSession struct {
	c     *redis.Client
	cfg   Config
	facts map[string]any
}

func (redisConnector) Open(ctx context.Context, g Dialer, cfg Config, secret []byte) (Session, error) {
	raw := strings.TrimSpace(string(secret))
	if raw == "" {
		return nil, errors.New("Redis URL is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "redis://" + raw
	}
	opt, err := redis.ParseURL(raw)
	if err != nil {
		return nil, errors.New("Redis URL is not valid (expected redis://[user:password@]host:port/db or rediss://…)")
	}
	host, _, err := net.SplitHostPort(opt.Addr)
	if err != nil {
		return nil, errors.New("Redis URL needs host:port")
	}
	if ip := net.ParseIP(host); ip != nil {
		if _, err := g.ValidateURL("https://" + net.JoinHostPort(host, "1")); err != nil {
			return nil, err
		}
	} else if _, err := g.ValidateURL("https://" + host); err != nil {
		return nil, err
	}
	opt.Dialer = g.DialContext
	opt.DialTimeout = 8 * time.Second
	opt.ReadTimeout = 10 * time.Second
	opt.WriteTimeout = 10 * time.Second
	opt.PoolSize = 4
	opt.MinIdleConns = 0
	opt.ConnMaxIdleTime = 2 * time.Minute
	opt.ClientName = "exorails-connector"
	c := redis.NewClient(opt)
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := c.Ping(pctx).Err(); err != nil {
		c.Close()
		return nil, errors.New(sanitizeRedisErr(err))
	}
	s := &redisSession{c: c, cfg: cfg, facts: map[string]any{}}
	if info, err := c.Info(pctx, "server").Result(); err == nil {
		for _, line := range strings.Split(info, "\n") {
			if strings.HasPrefix(line, "redis_version:") || strings.HasPrefix(line, "valkey_version:") {
				s.facts["serverVersion"] = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
			}
		}
	}
	return s, nil
}

func (s *redisSession) Facts() map[string]any          { return s.facts }
func (s *redisSession) Ping(ctx context.Context) error { return s.c.Ping(ctx).Err() }
func (s *redisSession) Close() error                   { return s.c.Close() }

func (s *redisSession) Call(ctx context.Context, name string, raw json.RawMessage) (*Result, error) {
	a, err := parseArgs(raw)
	if err != nil {
		return errResult("%v", err), nil
	}
	limit := s.cfg.integer("maxItems", 200, 1, 2000)
	switch name {
	case "get":
		return s.get(ctx, a.str("key"), limit)
	case "scan":
		return s.scan(ctx, a, limit)
	case "info":
		section := a.str("section")
		var res string
		var err error
		if section == "" {
			res, err = s.c.Info(ctx).Result()
		} else {
			res, err = s.c.Info(ctx, section).Result()
		}
		if err != nil {
			return errResult("%s", sanitizeRedisErr(err)), nil
		}
		return &Result{Text: clipOutput(res)}, nil
	case "command":
		return s.command(ctx, a.strings("args"))
	case "set":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		key, val := a.str("key"), a.str("value")
		if key == "" {
			return errResult("key is required"), nil
		}
		ttl := time.Duration(a.integer("ttlSeconds", 0, 0, 1<<30)) * time.Second
		if err := s.c.Set(ctx, key, val, ttl).Err(); err != nil {
			return errResult("%s", sanitizeRedisErr(err)), nil
		}
		return &Result{Text: "OK"}, nil
	case "del":
		if s.cfg.ReadOnly() {
			return errResult("%v", ErrReadOnly), nil
		}
		keys := a.strings("keys")
		if len(keys) == 0 {
			return errResult("keys is required"), nil
		}
		n, err := s.c.Del(ctx, keys...).Result()
		if err != nil {
			return errResult("%s", sanitizeRedisErr(err)), nil
		}
		return &Result{Text: fmt.Sprintf("%d key(s) deleted", n)}, nil
	}
	return nil, ErrUnknownTool
}

func (s *redisSession) get(ctx context.Context, key string, limit int) (*Result, error) {
	if key == "" {
		return errResult("key is required"), nil
	}
	typ, err := s.c.Type(ctx, key).Result()
	if err != nil {
		return errResult("%s", sanitizeRedisErr(err)), nil
	}
	var out any
	switch typ {
	case "none":
		return &Result{Text: "(nil) — key does not exist"}, nil
	case "string":
		out, err = s.c.Get(ctx, key).Result()
	case "hash":
		out, err = s.c.HGetAll(ctx, key).Result()
	case "list":
		out, err = s.c.LRange(ctx, key, 0, int64(limit-1)).Result()
	case "set":
		out, _, err = s.c.SScan(ctx, key, 0, "*", int64(limit)).Result()
	case "zset":
		out, err = s.c.ZRangeWithScores(ctx, key, 0, int64(limit-1)).Result()
	case "stream":
		out, err = s.c.XRevRangeN(ctx, key, "+", "-", int64(limit)).Result()
	default:
		return errResult("type %s is not readable with get; use command", typ), nil
	}
	if err != nil {
		return errResult("%s", sanitizeRedisErr(err)), nil
	}
	ttl, _ := s.c.TTL(ctx, key).Result()
	j, _ := json.MarshalIndent(map[string]any{"key": key, "type": typ, "ttlSeconds": int64(ttl.Seconds()), "value": out}, "", "  ")
	return &Result{Text: clipOutput(string(j))}, nil
}

func (s *redisSession) scan(ctx context.Context, a args, limit int) (*Result, error) {
	match := a.str("match")
	if match == "" {
		match = "*"
	}
	count := a.integer("count", limit, 1, 2000)
	var cursor uint64
	_, _ = fmt.Sscanf(a.str("cursor"), "%d", &cursor)
	keys, next, err := s.c.ScanType(ctx, cursor, match, int64(count), a.str("type")).Result()
	if err != nil {
		return errResult("%s", sanitizeRedisErr(err)), nil
	}
	rows := make([][]any, 0, len(keys))
	for _, k := range keys {
		t, _ := s.c.Type(ctx, k).Result()
		rows = append(rows, []any{k, t})
	}
	text := table([]string{"key", "type"}, rows, false)
	if next != 0 {
		text += fmt.Sprintf("\nnext cursor: %d", next)
	} else {
		text += "\nscan complete"
	}
	return &Result{Text: text}, nil
}

func (s *redisSession) command(ctx context.Context, cmd []string) (*Result, error) {
	if len(cmd) == 0 {
		return errResult("args is required: command name then arguments"), nil
	}
	name := strings.ToUpper(strings.TrimSpace(cmd[0]))
	switch {
	case redisReadCommands[name]:
	case redisWriteCommands[name]:
		if s.cfg.ReadOnly() {
			return errResult("%s is a write command and this connector is read-only", name), nil
		}
	default:
		return errResult("%s is not allowed through this connector", name), nil
	}
	if name == "KEYS" {
		return errResult("KEYS blocks the server; use the scan tool"), nil
	}
	argv := make([]any, len(cmd))
	for i, c := range cmd {
		argv[i] = c
	}
	res, err := s.c.Do(ctx, argv...).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return &Result{Text: "(nil)"}, nil
		}
		return errResult("%s", sanitizeRedisErr(err)), nil
	}
	j, _ := json.MarshalIndent(res, "", "  ")
	return &Result{Text: clipOutput(string(j))}, nil
}

func sanitizeRedisErr(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "://") || strings.Contains(strings.ToLower(msg), "dial") {
		return "connection failed"
	}
	if strings.Contains(strings.ToUpper(msg), "AUTH") || strings.Contains(strings.ToLower(msg), "password") {
		return "authentication failed"
	}
	return msg
}
