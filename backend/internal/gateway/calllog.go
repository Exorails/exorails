package gateway

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Exorails/exorails/backend/internal/model"
	"github.com/Exorails/exorails/backend/internal/store"
)

// callLog batches call rows and writes them with COPY off the request path.
type callLog struct {
	st      *store.Store
	ch      chan model.Call
	dropped atomic.Int64
	done    chan struct{}
}

func newCallLog(st *store.Store, buffer int) *callLog {
	return &callLog{st: st, ch: make(chan model.Call, buffer), done: make(chan struct{})}
}

// record enqueues a row; it never blocks the request.
func (l *callLog) record(c model.Call) {
	select {
	case l.ch <- c:
	default:
		l.dropped.Add(1)
	}
}

// run flushes every 200ms or 500 rows until ctx ends, then drains.
func (l *callLog) run(ctx context.Context) {
	defer close(l.done)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	batch := make([]model.Call, 0, 500)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if _, err := l.st.InsertCalls(fctx, batch); err != nil {
			slog.Error("calllog: insert failed", "rows", len(batch), "err", err)
		}
		cancel()
		batch = batch[:0]
	}
	for {
		select {
		case c := <-l.ch:
			batch = append(batch, c)
			if len(batch) >= 500 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case c := <-l.ch:
					batch = append(batch, c)
				default:
					flush()
					return
				}
			}
		}
	}
}

// wait blocks until run has drained.
func (l *callLog) wait() { <-l.done }
