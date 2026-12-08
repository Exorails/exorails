package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
)

// The worker runs every job that raises a staff alert (late purges,
// capacity, disk, embeddings), so a worker that is down or restarting in a
// loop must show by itself: while Run is active it touches a file, which
// the container's healthcheck reads (deploy/docker-compose.prod.yml, and
// deploy.sh waits for it), and writes model.WorkerHeartbeatKey in Redis,
// which Admin → System shows with the worker's version, start time and
// switches (expiring after three missed beats).

// DefaultHeartbeatFile is the file cmd/worker beats into.
const DefaultHeartbeatFile = "/tmp/exorails-worker-heartbeat"

// heartbeatEvery is how often the worker beats.
const heartbeatEvery = 30 * time.Second

// heartbeat beats until ctx ends.
func (w *Worker) heartbeat(ctx context.Context, started time.Time) {
	every := w.HeartbeatEvery
	if every <= 0 {
		every = heartbeatEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		w.beat(ctx, started, 3*every)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if ctx.Err() != nil { // both were ready: select picks either
				return
			}
		}
	}
}

// beat touches the heartbeat file and writes the Redis key.
func (w *Worker) beat(ctx context.Context, started time.Time, ttl time.Duration) {
	now := time.Now()
	if w.HeartbeatFile != "" {
		if err := os.WriteFile(w.HeartbeatFile, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
			slog.Warn("worker: heartbeat file", "err", err)
		}
	}
	if w.rdb == nil {
		return
	}
	hb := model.WorkerHeartbeat{At: now.UTC(), StartedAt: started.UTC(), Version: w.cfg.GitSHA, Cron: w.cfg.EnableCron}
	b, _ := json.Marshal(hb)
	if err := w.rdb.Set(ctx, model.WorkerHeartbeatKey, b, ttl).Err(); err != nil && ctx.Err() == nil {
		slog.Warn("worker: heartbeat", "err", err)
	}
}
