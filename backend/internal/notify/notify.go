// Package notify sends the emails that several processes may each have a
// reason to send, exactly once. The API, the worker and every gateway
// replica refresh OAuth grants, and whichever of them sees a grant die is
// the one that warns; a mark in Redis keeps the others quiet.
package notify

import (
	"context"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// Deps is what a notification needs; each process passes its own.
type Deps struct {
	Store  *store.Store
	Redis  *redis.Client // the mark shared by every process; nil: this process only
	Mailer mailer.Mailer
	AppURL string // the console, e.g. https://app.exorails.net
	// OnGrantExpired optionally notifies external channels (e.g. webhooks) once per lapse.
	OnGrantExpired func(orgID, envID, envName, label, reason, link string)
}

// markTTL is how long a mark is kept: longer than a grant stays expired
// before someone looks at it.
const markTTL = 40 * 24 * time.Hour

// GrantExpired warns, once per lapse, that an OAuth grant stopped working.
//
//   - A shared grant emails the organization's owners and admins, with a
//     link to where the tool is authorized again (GrantLink).
//   - A person's own grant emails that person, with a link that opens the
//     gateway with the connection offered (ConnectLink): nobody else can
//     renew it.
//
// A lapse is one version of the grant row: a grant authorized again and
// lapsing again warns again, while every process that saw the same lapse
// sends nothing more. Everything is read before the mark is taken, so a
// failed read leaves the warning to the next process that sees the lapse.
// Errors are logged, never returned: the caller is a refresh that already
// failed.
func GrantExpired(ctx context.Context, d Deps, grant *model.OAuthGrant, reason string) {
	if grant == nil || d.Store == nil || d.Mailer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ts, err := d.Store.ToolServerByIDAny(ctx, grant.ToolServerID)
	if err != nil {
		return // the tool server was removed meanwhile
	}
	env, err := d.Store.EnvironmentByIDAdmin(ctx, grant.EnvID)
	if err != nil || env.DeletedAt != nil {
		return
	}
	label := ts.Label
	if label == "" {
		label = ts.Alias
	}
	var msgs []mailer.Message
	if grant.UserID != nil {
		// A person may connect several accounts: the one that lapsed.
		if a := grant.Account(); a != "" {
			label += " (" + a + ")"
		}
		u, err := d.Store.UserByID(ctx, *grant.UserID)
		if err != nil {
			return
		}
		msgs = append(msgs, mailer.ConnectionExpired(u.Email, label, env.Name, ConnectLink(d.AppURL, env, ts)))
	} else {
		members, err := d.Store.Members(ctx, env.OrgID)
		if err != nil {
			slog.Warn("notify: grant email recipients", "grant", grant.ID, "err", err)
			return
		}
		link := GrantLink(d.AppURL, env, ts)
		for _, m := range members {
			if m.Role == model.RoleOwner || m.Role == model.RoleAdmin {
				msgs = append(msgs, mailer.GrantExpired(m.Email, label, env.Name, link))
			}
		}
	}
	if len(msgs) == 0 || !once(ctx, d.Redis, "notify:grant_expired:"+grant.ID+":"+lapse(grant)) {
		return
	}
	slog.Info("notify: grant expired", "grant", grant.ID, "tool", ts.ID, "env", env.ID, "personal", grant.UserID != nil, "reason", reason, "emails", len(msgs))
	if d.OnGrantExpired != nil {
		d.OnGrantExpired(env.OrgID, env.ID, env.Name, label, reason, GrantLink(d.AppURL, env, ts))
	}
	for _, m := range msgs {
		if err := d.Mailer.Send(ctx, m); err != nil {
			slog.Warn("notify: grant email", "grant", grant.ID, "personal", grant.UserID != nil, "err", err)
		}
	}
}

// GrantLink is where an admin authorizes a shared tool again: the tools of
// its gateway in the console, whose table offers Authorize for a server
// that needs it.
func GrantLink(appURL string, env *model.Environment, ts *model.ToolServer) string {
	return appURL + "/gateways/" + url.PathEscape(env.Slug) + "/tools"
}

// ConnectLink opens the Connect tab of a gateway, whose "Your accounts" list
// is where a person connects their own account for a personal tool.
func ConnectLink(appURL string, env *model.Environment, ts *model.ToolServer) string {
	return appURL + "/gateways/" + url.PathEscape(env.Slug) + "/connect?connect=" + url.QueryEscape(ts.ID)
}

// lapse names one version of a grant: its row changes whenever it is
// authorized or refreshed again.
func lapse(g *model.OAuthGrant) string {
	return g.UpdatedAt.UTC().Format("20060102T150405.000000000")
}

// local keeps the marks of a process without Redis, or while Redis fails.
var local = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

// once reports whether this is the first time key is marked: through Redis
// for every process when it answers, else for this process.
func once(ctx context.Context, rdb *redis.Client, key string) bool {
	if rdb != nil {
		ok, err := rdb.SetNX(ctx, key, 1, markTTL).Result()
		if err == nil {
			return ok
		}
		slog.Warn("notify: redis mark", "err", err)
	}
	local.Lock()
	defer local.Unlock()
	now := time.Now()
	if len(local.m) >= 10000 {
		for k, at := range local.m {
			if now.Sub(at) >= markTTL {
				delete(local.m, k)
			}
		}
		if len(local.m) >= 10000 {
			local.m = map[string]time.Time{}
		}
	}
	if at, seen := local.m[key]; seen && now.Sub(at) < markTTL {
		return false
	}
	local.m[key] = now
	return true
}
