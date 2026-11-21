package linemanager

import (
	"context"
	"slices"
	"time"
)

type concurrencyStats struct {
	Current      int `json:"current"`
	Peak         int `json:"peak_1m"`
	Successful1m int `json:"successful_1m"`
}

// Read one snapshot, including requests that were active at the window boundary.
// Running and recently closed rows are both indexed; trace payloads are not read.
func (m *Manager) concurrency(ctx context.Context, userID *int, now time.Time) (concurrencyStats, error) {
	cutoff := now.Add(-time.Minute).UnixNano()
	query := m.db.WithContext(ctx).Model(&Trace{}).
		Select("created_at, registered_ns, closed_ns, status").
		Where("(status = ? OR closed_ns > ?)", "running", cutoff)
	if userID != nil {
		query = query.Where("user_id = ?", *userID)
	}
	var rows []struct {
		CreatedAt, RegisteredNS, ClosedNS int64
		Status                            string
	}
	var stats concurrencyStats
	if err := query.Scan(&rows).Error; err != nil {
		return stats, err
	}

	// A timestamp delta represents all starts and finishes at that instant.
	deltas := make(map[int64]int)
	for _, row := range rows {
		if row.Status == "success" && row.ClosedNS <= now.UnixNano() {
			stats.Successful1m++
		}
		start := row.RegisteredNS
		if start == 0 {
			start = time.Unix(row.CreatedAt, 0).UnixNano()
		}
		if row.Status == "running" {
			stats.Current++
		} else {
			if row.ClosedNS <= start {
				continue
			}
			deltas[row.ClosedNS]--
		}
		deltas[max(start, cutoff)]++
	}
	times := make([]int64, 0, len(deltas))
	for at := range deltas {
		times = append(times, at)
	}
	slices.Sort(times)
	active := 0
	for _, at := range times {
		active += deltas[at]
		stats.Peak = max(stats.Peak, active)
	}
	return stats, nil
}
