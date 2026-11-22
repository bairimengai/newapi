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

type concurrencyFilter struct {
	UserID                      *int
	Alias, Model, ReturnedModel string
}

// Read one snapshot, including requests that were active at the window boundary.
// Running and recently closed rows are both indexed; trace payloads are not read.
func (m *Manager) concurrency(ctx context.Context, filter concurrencyFilter, now time.Time) (concurrencyStats, error) {
	cutoff := now.Add(-time.Minute).UnixNano()
	query := m.db.WithContext(ctx).Model(&Trace{}).
		Where("(line_manager_traces.status = ? OR closed_ns > ?)", "running", cutoff)
	if filter.UserID != nil {
		query = query.Where("user_id = ?", *filter.UserID)
	}
	if filter.Alias != "" {
		query = query.Where("line_manager_traces.alias = ?", filter.Alias)
	}
	fields := "line_manager_traces.id, line_manager_traces.created_at, registered_ns, closed_ns, line_manager_traces.status"
	byAttempt := filter.Model != "" || filter.ReturnedModel != ""
	if byAttempt {
		query = query.Joins("JOIN line_manager_attempts a ON a.trace_id = line_manager_traces.id").
			Where("a.phase <> ? OR a.phase IS NULL", "not_dispatched")
		if filter.Model != "" {
			query = query.Where("a.model = ?", filter.Model)
		}
		if filter.ReturnedModel != "" {
			query = query.Where("a.returned_model = ?", filter.ReturnedModel)
		}
		fields += ", a.started_ms, a.elapsed_ms, a.phase, a.success"
		query = query.Order("line_manager_traces.id, a.started_ms, a.number")
	}

	var rows []struct {
		ID, Status, Phase                                       string
		CreatedAt, RegisteredNS, ClosedNS, StartedMS, ElapsedMS int64
		Success                                                 bool
	}
	var stats concurrencyStats
	if err := query.Select(fields).Scan(&rows).Error; err != nil {
		return stats, err
	}

	deltas := make(map[int64]int)
	var lastID, successfulID string
	var previousEnd int64
	for _, row := range rows {
		start, end := row.RegisteredNS, row.ClosedNS
		if start == 0 {
			start = time.Unix(row.CreatedAt, 0).UnixNano()
		}
		active := row.Status == "running"
		if byAttempt {
			start += row.StartedMS * int64(time.Millisecond)
			active = active && row.Phase == "running"
			if !active && row.Phase != "running" {
				end = start + row.ElapsedMS*int64(time.Millisecond)
				if row.ClosedNS > 0 {
					end = min(end, row.ClosedNS)
				}
			}
		}
		if row.Status == "success" && row.ClosedNS <= now.UnixNano() && (!byAttempt || row.Success) && successfulID != row.ID {
			stats.Successful1m++
			successfulID = row.ID
		}
		if active {
			end = now.UnixNano() + 1
		}
		start = max(start, cutoff)
		if lastID == row.ID {
			start = max(start, previousEnd)
		} else {
			lastID, previousEnd = row.ID, 0
		}
		if end <= start || start > now.UnixNano() {
			continue
		}
		previousEnd = end
		if active {
			stats.Current++
		}
		deltas[start]++
		deltas[end]--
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
