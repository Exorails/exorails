package store

import (
	"context"
	"time"
)

// DailyStatsRow is one day's signup and conversion statistics.
type DailyStatsRow struct {
	Day                  time.Time        `db:"day" json:"day"`
	Signups              int              `db:"signups" json:"signups"`
	SignupsBySource      map[string]int   `json:"signupsBySource"`
	SignupsByCampaign    map[string]int   `json:"signupsByCampaign"`
	FirstPaidConversions int              `db:"first_paid" json:"firstPaidConversions"`
	ConversionsByPlan    map[string]int   `json:"conversionsByPlan"`
	RevenueByPlan        map[string]int64 `json:"revenueByPlan"` // tax-exclusive cents
	Currencies           []string         `json:"currencies"`
}

// DailyStats returns per-day signup and conversion stats from `from` to `to` (inclusive).
func (s *Store) DailyStats(ctx context.Context, from, to time.Time) ([]DailyStatsRow, error) {
	// Aggregate signups by day with UTM breakdown
	toEnd := to.Add(24 * time.Hour)
	signupRows, err := many[struct {
		Day      time.Time `db:"day"`
		Source   *string   `db:"source"`
		Campaign *string   `db:"campaign"`
		Count    int       `db:"count"`
	}](ctx, s.db, `
		select date_trunc('day', created_at at time zone 'UTC') as day,
			   attribution_source as source,
			   attribution_campaign as campaign,
			   count(*) as count
		from users
		where created_at >= $1 and created_at < $2
		  and deleted_at is null
		group by date_trunc('day', created_at at time zone 'UTC'), attribution_source, attribution_campaign
		order by day
	`, from, toEnd)
	if err != nil {
		return nil, err
	}

	// Aggregate first payments by day with plan breakdown
	paymentRows, err := many[struct {
		Day      time.Time `db:"day"`
		PlanCode string    `db:"plan_code"`
		Currency string    `db:"currency"`
		Amount   int64     `db:"amount"`
		Count    int       `db:"count"`
	}](ctx, s.db, `
		select date_trunc('day', o.first_paid_at at time zone 'UTC') as day,
			   o.plan_code,
			   coalesce(o.billing_currency, 'eur') as currency,
			   0 as amount,
			   count(*) as count
		from orgs o
		where o.first_paid_at >= $1 and o.first_paid_at < $2
		  and o.deleted_at is null
		group by date_trunc('day', o.first_paid_at at time zone 'UTC'), o.plan_code, o.billing_currency
		order by day
	`, from, toEnd)
	if err != nil {
		return nil, err
	}

	// Build the result map
	// Days are UTC dates, keyed by their text: time.Time keys would compare
	// locations too, and a day read from Postgres (UTC) would never match
	// the same day built from the caller's dates.
	dayOf := func(t time.Time) time.Time {
		y, m, d := t.UTC().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	dayMap := make(map[string]*DailyStatsRow)

	// Process signups
	for _, r := range signupRows {
		day := dayOf(r.Day)
		key := day.Format(time.DateOnly)
		if _, ok := dayMap[key]; !ok {
			dayMap[key] = &DailyStatsRow{
				Day:               day,
				SignupsBySource:   make(map[string]int),
				SignupsByCampaign: make(map[string]int),
				ConversionsByPlan: make(map[string]int),
				RevenueByPlan:     make(map[string]int64),
			}
		}
		row := dayMap[key]
		row.Signups += r.Count
		if r.Source != nil && *r.Source != "" {
			row.SignupsBySource[*r.Source] += r.Count
		}
		if r.Campaign != nil && *r.Campaign != "" {
			row.SignupsByCampaign[*r.Campaign] += r.Count
		}
	}

	// Process payments
	for _, r := range paymentRows {
		day := dayOf(r.Day)
		key := day.Format(time.DateOnly)
		if _, ok := dayMap[key]; !ok {
			dayMap[key] = &DailyStatsRow{
				Day:               day,
				SignupsBySource:   make(map[string]int),
				SignupsByCampaign: make(map[string]int),
				ConversionsByPlan: make(map[string]int),
				RevenueByPlan:     make(map[string]int64),
			}
		}
		row := dayMap[key]
		row.FirstPaidConversions += r.Count
		row.ConversionsByPlan[r.PlanCode] += r.Count
		row.RevenueByPlan[r.PlanCode] += r.Amount * int64(r.Count)
		// Track currencies seen
		found := false
		for _, c := range row.Currencies {
			if c == r.Currency {
				found = true
				break
			}
		}
		if !found {
			row.Currencies = append(row.Currencies, r.Currency)
		}
	}

	// Convert map to sorted slice
	result := make([]DailyStatsRow, 0, len(dayMap))
	current := dayOf(from)
	end := dayOf(to)
	for !current.After(end) {
		if row, ok := dayMap[current.Format(time.DateOnly)]; ok {
			result = append(result, *row)
		} else {
			// Include days with no activity
			result = append(result, DailyStatsRow{
				Day:               current,
				SignupsBySource:   make(map[string]int),
				SignupsByCampaign: make(map[string]int),
				ConversionsByPlan: make(map[string]int),
				RevenueByPlan:     make(map[string]int64),
				Currencies:        []string{},
			})
		}
		current = current.AddDate(0, 0, 1)
	}

	return result, nil
}
