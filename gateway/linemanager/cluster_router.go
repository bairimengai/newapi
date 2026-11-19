package linemanager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"local/newapi/routekit"
)

type ClusterCursor struct {
	ID        string `gorm:"primaryKey;size:64"`
	Revision  int64
	Cursor    int
	Signature string `gorm:"size:64"`
	Payload   LargeText
	UpdatedAt int64 `gorm:"index"`
}

func (ClusterCursor) TableName() string { return "line_manager_cluster_cursors" }

// mutateCursor uses a transaction and optimistic revision fencing, including on
// SQLite. A selected target is returned only after the cursor commits.
func (m *Manager) mutateCursor(ctx context.Context, key string, fn func(*ClusterCursor) error) error {
	id := clusterKey(m.cluster.namespace, key)
	err := coordinationTransaction(ctx, m.db, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ClusterCursor{ID: id}).Error; err != nil {
			return err
		}
		q := tx.Where("id = ?", id)
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row ClusterCursor
		if err := q.First(&row).Error; err != nil {
			return err
		}
		revision := row.Revision
		if err := fn(&row); err != nil {
			return err
		}
		res := tx.Model(&ClusterCursor{}).Where("id = ? AND revision = ?", id, revision).Updates(map[string]any{"revision": revision + 1, "cursor": row.Cursor, "signature": row.Signature, "payload": row.Payload, "updated_at": time.Now().Unix()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoordination, err)
	}
	return nil
}

func (m *Manager) PickChannel(ctx context.Context, l routekit.Line, p routekit.Pool, candidates []routekit.Channel) (routekit.Channel, error) {
	var chosen routekit.Channel
	if len(candidates) == 0 {
		return chosen, routekit.ErrExhausted
	}
	stateKey := clusterKey("channel", l.ID, fmt.Sprint(l.Version), p.Alias, fmt.Sprint(candidates[0].Priority))
	err := m.mutateCursor(ctx, stateKey, func(row *ClusterCursor) error {
		if p.Mode == routekit.Weighted {
			parts := make([]string, 0, len(candidates)*2)
			for _, c := range candidates {
				parts = append(parts, fmt.Sprint(c.ID), fmt.Sprint(c.Weight))
			}
			signature := clusterKey(parts...)
			current := map[int]int64{}
			if row.Signature == signature && row.Payload != "" {
				if err := common.UnmarshalJsonStr(string(row.Payload), &current); err != nil {
					return err
				}
			}
			var best, total int64
			for i, c := range candidates {
				w := int64(c.Weight)
				total += w
				current[c.ID] += w
				if i == 0 || current[c.ID] > best {
					chosen = c
					best = current[c.ID]
				}
			}
			current[chosen.ID] -= total
			payload, err := common.Marshal(current)
			if err != nil {
				return err
			}
			row.Payload = LargeText(payload)
			row.Signature = signature
			return nil
		}
		allowed := map[int]routekit.Channel{}
		for _, c := range candidates {
			allowed[c.ID] = c
		}
		for offset := range len(p.Channels) {
			idx := (row.Cursor + offset) % len(p.Channels)
			if ch, ok := allowed[p.Channels[idx].ID]; ok {
				chosen = ch
				row.Cursor = (idx + 1) % len(p.Channels)
				return nil
			}
		}
		return routekit.ErrExhausted
	})
	return chosen, err
}

func (m *Manager) ModelOrder(ctx context.Context, l routekit.Line, p routekit.Pool, ch routekit.Channel, eligible []routekit.Model) ([]routekit.Model, error) {
	allowed := map[string]bool{}
	for _, model := range eligible {
		allowed[model.Name] = true
	}
	start := 0
	if ch.ModelMode == routekit.Rotate {
		err := m.mutateCursor(ctx, clusterKey("model", l.ID, fmt.Sprint(l.Version), p.Alias, fmt.Sprint(ch.ID)), func(row *ClusterCursor) error {
			for offset := range len(ch.Models) {
				idx := (row.Cursor + offset) % len(ch.Models)
				if allowed[ch.Models[idx].Name] {
					start = idx
					row.Cursor = (idx + 1) % len(ch.Models)
					return nil
				}
			}
			return routekit.ErrExhausted
		})
		if err != nil {
			return nil, err
		}
	}
	result := make([]routekit.Model, 0, len(eligible))
	for offset := range len(ch.Models) {
		model := ch.Models[(start+offset)%len(ch.Models)]
		if allowed[model.Name] {
			result = append(result, model)
		}
	}
	return result, nil
}

type ClusterAdmission struct {
	ID        string `gorm:"primaryKey;size:100"`
	Cluster   string `gorm:"size:100;index"`
	ChannelID int    `gorm:"index"`
	State     string `gorm:"size:20;index"`
	ExpiresAt int64  `gorm:"index"`
	CreatedAt int64
}

func (ClusterAdmission) TableName() string { return "line_manager_cluster_admissions" }

func (m *Manager) acquireSharedAdmission(ctx context.Context, channel int, cfg ExecutionConfig) (func(), error) {
	if !m.clustered() {
		return m.execution.acquire(ctx, channel, cfg, false)
	}
	id := common.NewRequestId()
	queued := false
	var queueDeadline time.Time
	clean := func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = coordinationTransaction(c, m.db, func(tx *gorm.DB) error {
			return tx.Where("id = ?", id).Delete(&ClusterAdmission{}).Error
		})
	}
	for {
		acquired := false
		if queued && time.Now().After(queueDeadline) {
			clean()
			return nil, errors.New("shared channel admission queue timed out")
		}
		lockDeadline := time.Now().Add(3 * time.Second)
		if queued {
			lockDeadline = minTime(lockDeadline, queueDeadline)
		}
		lockCtx, cancel := context.WithDeadline(ctx, lockDeadline)
		lease, err := m.acquireClusterLease(lockCtx, fmt.Sprintf("admission/%d", channel), 10*time.Second)
		cancel()
		if err != nil {
			clean()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if queued && !time.Now().Before(queueDeadline) {
				return nil, errors.New("shared channel admission queue timed out")
			}
			return nil, err
		}
		nextQueued, nextQueueDeadline := queued, queueDeadline
		transactionCtx := ctx
		transactionCancel := func() {}
		if queued {
			transactionCtx, transactionCancel = context.WithDeadline(ctx, queueDeadline)
		}
		err = coordinationTransaction(transactionCtx, m.db, func(tx *gorm.DB) error {
			// Only expose these decisions after commit; a lock-conflict retry
			// starts from the last committed queue state.
			acquired = false
			nextQueued, nextQueueDeadline = queued, queueDeadline
			if queued && time.Now().After(queueDeadline) {
				return errors.New("shared channel admission queue timed out")
			}
			if err := fenceLease(tx, lease); err != nil {
				return err
			}
			now, err := databaseMillis(tx)
			if err != nil {
				return err
			}
			base := func() *gorm.DB {
				return tx.Model(&ClusterAdmission{}).Where("cluster = ? AND channel_id = ?", m.cluster.namespace, channel)
			}
			if err := base().Where("expires_at <= ?", now).Delete(&ClusterAdmission{}).Error; err != nil {
				return err
			}
			if queued {
				var exists int64
				if err := base().Where("id = ? AND state = ?", id, "queued").Count(&exists).Error; err != nil {
					return err
				}
				if exists != 1 {
					return errors.New("shared channel admission queue reservation expired")
				}
			}
			var active, waiting int64
			if err := base().Where("state = ?", "active").Count(&active).Error; err != nil {
				return err
			}
			if err := base().Where("state = ?", "queued").Count(&waiting).Error; err != nil {
				return err
			}
			// FIFO admission among queued callers, ordered by database time and ID.
			first := ""
			if waiting > 0 {
				var row ClusterAdmission
				if err := base().Where("state = ?", "queued").Order("created_at, id").First(&row).Error; err != nil {
					return err
				}
				first = row.ID
			}
			if (cfg.MaxInflightPerChannel == 0 || active < int64(cfg.MaxInflightPerChannel)) && (first == "" || first == id) {
				deadline, hasDeadline := ctx.Deadline()
				if !hasDeadline {
					return errors.New("shared admission requires the line request deadline")
				}
				ttl := time.Until(deadline)
				if ttl <= 0 {
					return context.DeadlineExceeded
				}
				row := ClusterAdmission{ID: id, Cluster: m.cluster.namespace, ChannelID: channel, State: "active", CreatedAt: now, ExpiresAt: now + ttl.Milliseconds()}
				if queued {
					updated := tx.Model(&ClusterAdmission{}).Where("id = ? AND state = ?", id, "queued").Updates(map[string]any{"state": row.State, "created_at": row.CreatedAt, "expires_at": row.ExpiresAt})
					if updated.Error != nil {
						return updated.Error
					}
					if updated.RowsAffected != 1 {
						return ErrConflict
					}
				} else if err := tx.Create(&row).Error; err != nil {
					return err
				}
				acquired = true
				return nil
			}
			if !queued {
				if waiting >= int64(cfg.MaxQueuedPerChannel) {
					return errors.New("shared channel concurrency and queue capacity exhausted")
				}
				row := ClusterAdmission{ID: id, Cluster: m.cluster.namespace, ChannelID: channel, State: "queued", CreatedAt: now, ExpiresAt: now + int64(cfg.normalized().QueueTimeoutMS)}
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
				nextQueued = true
				nextQueueDeadline = time.Now().Add(time.Duration(cfg.normalized().QueueTimeoutMS) * time.Millisecond)
			}
			return nil
		})
		transactionCancel()
		m.releaseClusterLease(lease)
		if err != nil {
			clean()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if queued && !time.Now().Before(queueDeadline) {
				return nil, errors.New("shared channel admission queue timed out")
			}
			return nil, err
		}
		queued, queueDeadline = nextQueued, nextQueueDeadline
		if acquired {
			return clean, nil
		}
		if time.Now().After(queueDeadline) {
			clean()
			return nil, errors.New("shared channel admission queue timed out")
		}
		select {
		case <-ctx.Done():
			clean()
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
