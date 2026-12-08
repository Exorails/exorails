// Package worker runs the background jobs: upstream probes, call-log rollups
// and retention, usage persistence, purges, and the sync of the catalog and
// skills index.
// Every run is recorded in job_runs; the admin can trigger any job through
// the Redis queue.
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/cache"
	"github.com/Exorails/exorails/backend/internal/config"
	"github.com/Exorails/exorails/backend/internal/mailer"
	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/plans"
	"github.com/Exorails/exorails/backend/internal/service"
	"github.com/Exorails/exorails/backend/internal/store"
)

// JobQueue mirrors httpapi.JobQueue (kept here to avoid the import).
const JobQueue = "exorails:jobs:queue"

// Worker schedules and runs jobs.
type Worker struct {
	cfg  *config.Config
	st   *store.Store
	rdb  *redis.Client
	svc  *service.Service
	mu   sync.Mutex
	busy map[string]bool
	// inflight counts running jobs so Run can wait for them at shutdown.
	inflight sync.WaitGroup
	// HeartbeatFile is touched while Run is active (the container's
	// healthcheck reads its age); empty: none. HeartbeatEvery is the beat
	// (30 s when zero).
	HeartbeatFile  string
	HeartbeatEvery time.Duration
}

// New builds a worker.
func New(cfg *config.Config, st *store.Store, rdb *redis.Client, svc *service.Service) *Worker {
	return &Worker{cfg: cfg, st: st, rdb: rdb, svc: svc, busy: map[string]bool{}}
}

type job struct {
	name  string
	every time.Duration
	at    func(t time.Time) bool // optional calendar condition
	run   func(ctx context.Context) (any, error)
	// alertAfter emails staff once the job failed that many runs in a row
	// (at most every 6 hours per job); zero: never.
	alertAfter int
}

func (w *Worker) jobs() []job {
	return []job{
		{name: "partitions", every: 6 * time.Hour, run: w.partitions},
		{name: "probes", every: 10 * time.Minute, run: w.probes},
		{name: "rollups", every: 15 * time.Minute, run: w.rollups},
		{name: "usage", every: time.Minute, run: w.usage},
		{name: "retention", every: 6 * time.Hour, run: w.retention},
		{name: "purge", every: 24 * time.Hour, run: w.purge},
		{name: "sessions", every: time.Hour, run: w.sessions},
		{name: "rewrap", every: 24 * time.Hour, run: w.rewrap},
		{name: "key_expiry", every: 6 * time.Hour, run: w.keyExpiry},
		// Calendar slot rather than "every 24h since start": a restart must
		// not re-import the registry.
		{name: "registry_sync", every: time.Hour, at: func(t time.Time) bool { return t.UTC().Hour() == 3 }, run: w.registrySync},
		{name: "registry_probe", every: 10 * time.Minute, run: w.registryProbe},
		// GitHub skills: discovered nightly, stars weekly per entry, origins re-read daily.
		{name: "skills_discover", every: time.Hour, at: func(t time.Time) bool { return t.UTC().Hour() == 4 }, run: w.skillsDiscover},
		{name: "skills_stars", every: time.Hour, run: w.skillsStars},
		{name: "skills_logos", every: time.Hour, run: w.skillsLogos},
		{name: "skills_refresh", every: time.Hour, at: func(t time.Time) bool { return t.UTC().Hour() == 5 }, run: w.skillsRefresh},
		{name: "registry_logos", every: 10 * time.Minute, run: w.registryLogos},
		{name: "registry_stars", every: 10 * time.Minute, run: w.registryStars},
	}
}

// rewrap moves environment keys to the current KEK version after a master
// key rotation (VAULT_MASTER_KEY_PREVIOUS + VAULT_KEY_VERSION bumped).
func (w *Worker) rewrap(ctx context.Context) (any, error) {
	envs, err := w.st.EnvironmentsWithKeyVersionNot(ctx, w.svc.Vault.Version(), 500)
	if err != nil {
		return nil, err
	}
	done, failed := 0, 0
	for _, e := range envs {
		wrapped, ver, err := w.svc.Vault.Rewrap(e.ID, e.DEKWrapped, e.KeyVersion)
		if err != nil {
			failed++
			continue
		}
		if err := w.st.SetEnvDEK(ctx, e.ID, wrapped, ver); err != nil {
			failed++
			continue
		}
		w.svc.InvalidateEnv(ctx, e.ID)
		done++
	}
	return map[string]any{"rewrapped": done, "failed": failed, "version": w.svc.Vault.Version()}, nil
}

// Run schedules every job and consumes manual triggers until ctx ends, then
// gives in-flight jobs a moment to stop so they release their locks and
// record their run (containers get about ten seconds before SIGKILL).
func (w *Worker) Run(ctx context.Context) {
	// Run returns once the heartbeat stopped: a worker that ended does not
	// beat any more.
	beating := make(chan struct{})
	go func() {
		defer close(beating)
		w.heartbeat(ctx, time.Now())
	}()
	defer func() { <-beating }()
	if w.cfg.EnableCron {
		for _, j := range w.jobs() {
			go w.schedule(ctx, j)
		}
	}
	if w.rdb != nil {
		go w.consume(ctx)
	}
	<-ctx.Done()
	done := make(chan struct{})
	go func() {
		w.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(25 * time.Second): // compose stop_grace_period is 30s
		slog.Warn("worker: jobs still running at shutdown")
	}
}

func (w *Worker) schedule(ctx context.Context, j job) {
	// Stagger first runs a little so replicas do not all hit the DB at once.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	lastCalendar := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		now := time.Now()
		if j.at == nil || (j.at(now) && lastCalendar != now.UTC().Format("2006-01-02")) {
			if j.at != nil {
				lastCalendar = now.UTC().Format("2006-01-02")
			}
			w.Execute(ctx, j.name, "schedule")
		}
		timer.Reset(j.every)
	}
}

// consume pops manual triggers pushed by the admin.
func (w *Worker) consume(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		res, err := w.rdb.BLPop(ctx, 5*time.Second, JobQueue).Result()
		if err != nil || len(res) < 2 {
			continue
		}
		parts := strings.SplitN(res[1], "|", 2)
		by := "admin"
		if len(parts) == 2 {
			by = parts[1]
		}
		// A queued trigger is a request to run once more, not to run now:
		// wait for a scheduled run of the same job to finish instead of
		// dropping the request.
		w.waitIdle(ctx, parts[0])
		w.Execute(ctx, parts[0], by)
	}
}

func (w *Worker) waitIdle(ctx context.Context, name string) {
	for {
		w.mu.Lock()
		busy := w.busy[name]
		w.mu.Unlock()
		if !busy {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// Execute runs one job by name with a lock, recording the run.
func (w *Worker) Execute(ctx context.Context, name, triggeredBy string) {
	var target *job
	for _, j := range w.jobs() {
		if j.name == name {
			jj := j
			target = &jj
		}
	}
	if target == nil {
		slog.Warn("worker: unknown job", "job", name)
		return
	}
	w.mu.Lock()
	if w.busy[name] {
		w.mu.Unlock()
		return
	}
	w.busy[name] = true
	w.mu.Unlock()
	w.inflight.Add(1)
	defer func() {
		w.mu.Lock()
		delete(w.busy, name)
		w.mu.Unlock()
		w.inflight.Done()
	}()

	// Cross-replica lock so only one worker runs a job at a time. A queued
	// trigger waits for the lock (a previous worker may have died mid-run
	// and left it until its TTL); a scheduled run simply skips.
	if w.rdb != nil {
		for {
			// TTL bounds the damage of a lock left by a killed process; every
			// job finishes well within it (batches are sized for it).
			okLock, err := w.rdb.SetNX(ctx, "joblock:"+name, "1", 15*time.Minute).Result()
			if err != nil || okLock {
				break
			}
			if triggeredBy == "schedule" {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
		defer w.rdb.Del(context.Background(), "joblock:"+name)
	}
	runID, err := w.st.StartJobRun(ctx, name, triggeredBy)
	if err != nil {
		slog.Error("worker: start run", "job", name, "err", err)
		return
	}
	jctx, cancel := context.WithTimeout(ctx, 25*time.Minute)
	defer cancel()
	start := time.Now()
	stats, runErr := target.run(jctx)
	if runErr != nil {
		slog.Error("worker: job failed", "job", name, "err", runErr, "ms", time.Since(start).Milliseconds())
	} else {
		slog.Info("worker: job ok", "job", name, "ms", time.Since(start).Milliseconds(), "stats", stats)
	}
	_ = w.st.FinishJobRun(context.Background(), runID, stats, runErr)
	if runErr != nil && target.alertAfter > 0 {
		w.alertFailing(ctx, target, runErr)
	}
}

// alertFailing emails staff when a watched job failed alertAfter runs in a
// row, at most once every 6 hours per job.
func (w *Worker) alertFailing(ctx context.Context, j *job, runErr error) {
	if w.svc == nil || w.svc.Mailer == nil || len(w.cfg.StaffEmails) == 0 {
		return
	}
	streak, err := w.st.FailedStreak(ctx, j.name, j.alertAfter)
	if err != nil || streak < j.alertAfter {
		return
	}
	if w.rdb != nil {
		ok, err := w.rdb.SetNX(ctx, "worker:failing:"+j.name, "1", 6*time.Hour).Result()
		if err == nil && !ok {
			return
		}
	}
	detail := runErr.Error()
	if len(detail) > 300 {
		detail = detail[:300] + "…"
	}
	for _, to := range w.cfg.StaffEmails {
		if err := w.svc.Mailer.Send(ctx, mailer.JobFailing(to, j.name, detail, streak, w.cfg.PublicAppURL+"/admin/system")); err != nil {
			slog.Warn("worker: failing job email", "job", j.name, "err", err)
		}
	}
}

// ---- jobs ----

func (w *Worker) partitions(ctx context.Context) (any, error) {
	if err := w.st.EnsureCallPartitions(ctx, 7); err != nil {
		return nil, err
	}
	return map[string]any{"ahead": 7}, nil
}

func (w *Worker) probes(ctx context.Context) (any, error) {
	// A shared authorization whose authorizer left the organization stops,
	// even when they left through a path that did not stop it at once.
	leavers, err := w.svc.PauseGrantsOfLeavers(ctx)
	if err != nil {
		return nil, err
	}
	list, err := w.st.ToolServersDueForProbe(ctx, 30*time.Minute, 200)
	if err != nil {
		return nil, err
	}
	statuses := map[string]int{}
	for _, ts := range list {
		if ctx.Err() != nil {
			break
		}
		env, err := w.st.EnvironmentByIDAdmin(ctx, ts.EnvID)
		if err != nil {
			continue
		}
		// A personal server is probed with one person's working grant, or
		// recorded as waiting for people to connect.
		if ts.AuthMode == model.AuthOAuth && !ts.Personal() {
			if g, err := w.st.GrantByToolServer(ctx, ts.ID); err != nil || g.Status != "active" {
				_ = w.st.SetToolServerStatus(ctx, ts.ID, model.ToolStatusNeedsAuth, "authorization required")
				statuses[model.ToolStatusNeedsAuth]++
				continue
			}
		}
		before := ts.Status
		status, _, _ := w.svc.ProbeToolServer(ctx, env, &ts)
		statuses[status]++
		if status != before {
			w.svc.InvalidateEnv(ctx, env.ID)
		}
	}
	return map[string]any{"probed": len(list), "statuses": statuses, "authorizerLeft": leavers}, nil
}

func (w *Worker) rollups(ctx context.Context) (any, error) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	n1, err := w.st.RollupDay(ctx, today)
	if err != nil {
		return nil, err
	}
	n2, err := w.st.RollupDay(ctx, today.AddDate(0, 0, -1))
	if err != nil {
		return nil, err
	}
	return map[string]any{"today": n1, "yesterday": n2}, nil
}

func (w *Worker) usage(ctx context.Context) (any, error) {
	if w.rdb == nil {
		return map[string]any{"orgs": 0}, nil
	}
	period := cache.Period(time.Now())
	var cursor uint64
	n := 0
	for {
		keys, next, err := w.rdb.Scan(ctx, cursor, "usage:*:"+period, 500).Result()
		if err != nil {
			return map[string]any{"orgs": n}, err
		}
		for _, k := range keys {
			parts := strings.Split(k, ":")
			if len(parts) != 3 {
				continue
			}
			orgID := parts[1]
			calls, _ := w.rdb.Get(ctx, k).Int64()
			org, err := w.st.OrgByID(ctx, orgID)
			if err != nil {
				continue
			}
			limits, err := w.svc.Limits(ctx, org)
			if err != nil {
				continue
			}
			if err := w.st.UpsertUsage(ctx, orgID, period, calls, limits.IncludedCalls, 0, plans.ProjectedCents(limits, calls)); err == nil {
				n++
			}
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	return map[string]any{"orgs": n}, nil
}

// deletedOrgLogs is how long a deleted company's audit and call logs are
// kept (its plan's retention applies meanwhile).
const deletedOrgLogs = 30 * 24 * time.Hour

// jobRunsKept is how long job runs are kept; the latest run of each job
// stays whatever its age.
const jobRunsKept = 30 * 24 * time.Hour

// retention drops whole partitions older than the longest plan retention,
// then applies per-org retention row by row inside live partitions.
func (w *Worker) retention(ctx context.Context) (any, error) {
	plansList, err := w.st.Plans(ctx)
	if err != nil {
		return nil, err
	}
	maxHours := 24
	for _, p := range plansList {
		if p.CallLogRetentionHours > maxHours {
			maxHours = p.CallLogRetentionHours
		}
	}
	dropped, err := w.st.DropCallPartitionsBefore(ctx, time.Now().Add(-time.Duration(maxHours)*time.Hour))
	if err != nil {
		return nil, err
	}
	orgs, err := w.st.AllOrgsForRetention(ctx)
	if err != nil {
		return nil, err
	}
	var rows, deletedOrgs int64
	byPlan := map[string]int{}
	for _, p := range plansList {
		byPlan[p.Code] = p.CallLogRetentionHours
	}
	for _, o := range orgs {
		if o.DeletedAt != nil && time.Since(*o.DeletedAt) >= deletedOrgLogs {
			// A company deleted 30 days ago: its logs (folder paths,
			// account addresses, addresses of callers) go whole.
			n, err := w.st.DeleteOrgLogs(ctx, o.ID)
			if err != nil {
				return nil, err
			}
			rows += n
			deletedOrgs++
			continue
		}
		hours := byPlan[o.PlanCode]
		if hours <= 0 {
			hours = 24
		}
		overrides, _ := w.st.LimitOverrides(ctx, o.ID)
		for _, ov := range overrides {
			if ov.Field == "call_log_retention_hours" && ov.ValueInt != nil {
				hours = int(*ov.ValueInt)
			}
		}
		n, err := w.st.DeleteCallsForOrgBefore(ctx, o.ID, time.Now().Add(-time.Duration(hours)*time.Hour))
		if err != nil {
			return nil, err
		}
		rows += n
		if days := auditDays(plansList, o.PlanCode); days > 0 {
			_, _ = w.st.PurgeAudit(ctx, o.ID, time.Now().Add(-time.Duration(days)*24*time.Hour))
		}
	}
	jobRuns, err := w.st.PurgeJobRuns(ctx, time.Now().Add(-jobRunsKept), 5000)
	if err != nil {
		return nil, err
	}
	return map[string]any{"droppedPartitions": dropped, "rowsDeleted": rows, "deletedOrgs": deletedOrgs, "jobRuns": jobRuns}, nil
}

func auditDays(list []model.PlanDefinition, code string) int {
	for _, p := range list {
		if p.Code == code {
			if p.AuditRetentionDays == 0 {
				return 30 // free/pro keep a month of audit for support
			}
			return p.AuditRetentionDays
		}
	}
	return 30
}

func (w *Worker) purge(ctx context.Context) (any, error) {
	tokens, _ := w.st.PurgeEmailTokens(ctx)
	codes, _ := w.st.PurgeOAuthCodes(ctx)
	return map[string]any{"emailTokens": tokens, "oauthCodes": codes}, nil
}

func (w *Worker) sessions(ctx context.Context) (any, error) {
	n, err := w.st.PurgeExpiredSessions(ctx)
	return map[string]any{"expired": n}, err
}

// String lists job names (for logs).
func (w *Worker) String() string {
	names := []string{}
	for _, j := range w.jobs() {
		names = append(names, j.name)
	}
	return fmt.Sprintf("jobs=%v", names)
}
