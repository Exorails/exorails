package gateway

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Exorails/exorails/backend/internal/cache"
)

// usage tracks monthly billable calls per org in Redis.
type usage struct {
	rdb *redis.Client
}

// count returns the calls recorded so far this month.
func (u *usage) count(ctx context.Context, orgID string) (int64, error) {
	if u.rdb == nil {
		return 0, nil
	}
	n, err := u.rdb.Get(ctx, cache.UsageKey(orgID, cache.Period(time.Now()))).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return n, err
}

// incr records one billable call and returns the new total.
func (u *usage) incr(ctx context.Context, orgID string) (int64, error) {
	if u.rdb == nil {
		return 0, nil
	}
	key := cache.UsageKey(orgID, cache.Period(time.Now()))
	pipe := u.rdb.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, 40*24*time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

// notifiedOnce returns true the first time a flag is set this month.
func (u *usage) notifiedOnce(ctx context.Context, orgID, what string) bool {
	if u.rdb == nil {
		return false
	}
	ok, err := u.rdb.SetNX(ctx, "notify:"+what+":"+orgID+":"+cache.Period(time.Now()), 1, 40*24*time.Hour).Result()
	return err == nil && ok
}

// retryAfter returns seconds until the month resets (UTC).
func retryAfter() int {
	now := time.Now().UTC()
	next := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	return int(next.Sub(now).Seconds())
}
