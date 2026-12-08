package worker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/testutil"
)

// TestWorkerHeartbeat: while Run is active the worker touches its
// heartbeat file and writes its heartbeat in Redis (version, start time,
// switches), again and again; once Run ends, the beats stop.
func TestWorkerHeartbeat(t *testing.T) {
	cfg := testutil.Config()
	cfg.EnableCron = false
	rdb := testutil.Redis(t)
	w := New(cfg, nil, rdb, nil)
	w.HeartbeatFile = filepath.Join(t.TempDir(), "heartbeat")
	w.HeartbeatEvery = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	stat := func() time.Time {
		t.Helper()
		var fi os.FileInfo
		var err error
		for range 100 {
			if fi, err = os.Stat(w.HeartbeatFile); err == nil {
				return fi.ModTime()
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no heartbeat file: %v", err)
		return time.Time{}
	}
	first := stat()
	time.Sleep(200 * time.Millisecond)
	if again := stat(); !again.After(first) {
		t.Fatalf("the heartbeat file was not touched again: %v then %v", first, again)
	}
	raw, err := rdb.Get(context.Background(), model.WorkerHeartbeatKey).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var hb model.WorkerHeartbeat
	if err := json.Unmarshal(raw, &hb); err != nil || hb.Version != "test" || time.Since(hb.At) > time.Second || hb.StartedAt.IsZero() {
		t.Fatalf("heartbeat %s %v", raw, err)
	}
	if ttl := rdb.PTTL(context.Background(), model.WorkerHeartbeatKey).Val(); ttl <= 0 || ttl > time.Second {
		t.Fatalf("ttl %v", ttl)
	}
	cancel()
	<-done
	last := stat()
	time.Sleep(200 * time.Millisecond)
	if stat() != last {
		t.Fatal("beats after Run ended")
	}
}
