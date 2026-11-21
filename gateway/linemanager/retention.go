package linemanager

import (
	"time"

	"gorm.io/gorm"
)

// Unknown spend, active notifications and live state never expire as diagnostics.
// Idempotency receipts are deliberately retained after payload removal.
func archiveQuery(db *gorm.DB, kind string, before int64) *gorm.DB {
	switch kind {
	case "probes":
		unsettled := db.Model(&ProbeAttempt{}).Select("task_id").Where("status IN ? OR cost_status = ?", []string{"reserved", "unknown_usage", "interrupted"}, "reserved")
		return db.Model(&ProbeTask{}).Where("finished_at > 0 AND finished_at < ? AND status NOT IN ? AND id NOT IN (?)", before, []string{"running", "queued", "paused"}, unsettled)
	case "notifications":
		active := db.Model(&Notification{}).Select("case_id").Where("status IN ?", []string{"pending", "sending"})
		pendingMessages := db.Model(&Notification{}).Select("id").Where("status IN ?", []string{"pending", "sending"})
		linked := db.Model(&NotificationEvent{}).Select("incident_id").Where("notification_id IN (?)", pendingMessages)
		protected := db.Model(&NotificationCaseEvent{}).Select("case_id").Where("incident_id IN (?)", linked)
		unhealthy := db.Model(&StateRecord{}).Select("key").Where("status <> ?", "available")
		return db.Model(&NotificationCase{}).Where("updated_at < ? AND id NOT IN (?) AND (status IN ? OR (status = ? AND entity_key NOT IN (?)))", before, active, []string{"resolved", "archived"}, "open", unhealthy).Where("id NOT IN (?)", protected)
	case "windows":
		return db.Model(&HealthWindow{}).Where("archived_at < ?", before)
	default:
		return db.Model(&MaintenanceRun{}).Where("created_at < ?", before)
	}
}

func (m *Manager) cleanArchives(db *gorm.DB, cfg DiagnosticsConfig, now time.Time) (int, error) {
	processed := 0
	for _, item := range []struct {
		kind string
		days int
	}{{"probes", cfg.ProbeDays}, {"notifications", cfg.NotificationDays}, {"windows", cfg.HealthWindowDays}, {"maintenance", cfg.MaintenanceDays}} {
		if item.days == 0 {
			continue
		}
		remaining := cfg.BatchSize
		for remaining > 0 {
			beforeProcessed := processed
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := m.controllerFence(tx); err != nil {
					return err
				}
				q := archiveQuery(tx, item.kind, now.Add(-time.Duration(item.days)*24*time.Hour).Unix()).Order("id").Limit(remaining)
				switch item.kind {
				case "probes":
					var ids []string
					if err := q.Limit(1).Pluck("id", &ids).Error; err != nil {
						return err
					}
					if len(ids) == 0 {
						return nil
					}
					if err := tx.Model(&ProbeTask{}).Where("id IN ?", ids).Update("details_expired", true).Error; err != nil {
						return err
					}
					var attempts []string
					if err := tx.Model(&ProbeAttempt{}).Where("task_id IN ?", ids).Order("id").Limit(remaining).Pluck("id", &attempts).Error; err != nil {
						return err
					}
					if len(attempts) > 0 {
						if err := tx.Where("id IN ?", attempts).Delete(&ProbeAttempt{}).Error; err != nil {
							return err
						}
						processed += len(attempts)
						return nil
					}
					if err := tx.Where("id IN ?", ids).Delete(&ProbeTask{}).Error; err != nil {
						return err
					}
					processed += len(ids)
				case "notifications":
					// One case per pass, bounded child batches. Expired detail is marked
					// before deletion, so resend cannot race a partly removed history.
					var ids []string
					if err := q.Limit(1).Pluck("id", &ids).Error; err != nil {
						return err
					}
					if len(ids) == 0 {
						return nil
					}
					if err := tx.Model(&NotificationCase{}).Where("id IN ?", ids).UpdateColumns(map[string]any{"details_expired": true, "status": "archived"}).Error; err != nil {
						return err
					}
					messageQuery := tx.Model(&Notification{}).Where("case_id IN ?", ids).Select("id")
					for _, child := range []any{&NotificationDelivery{}, &NotificationEvent{}, &NotificationResend{}} {
						var childIDs []string
						if err := tx.Model(child).Where("notification_id IN (?)", messageQuery).Order("id").Limit(remaining).Pluck("id", &childIDs).Error; err != nil {
							return err
						}
						if len(childIDs) > 0 {
							if err := tx.Where("id IN ?", childIDs).Delete(child).Error; err != nil {
								return err
							}
							processed += len(childIDs)
							return nil
						}
					}
					var messages []uint64
					if err := messageQuery.Order("id").Limit(remaining).Pluck("id", &messages).Error; err != nil {
						return err
					}
					if len(messages) > 0 {
						if err := tx.Where("id IN ?", messages).Delete(&Notification{}).Error; err != nil {
							return err
						}
						processed += len(messages)
						return nil
					}
					var incidents []uint64
					if err := tx.Model(&NotificationCaseEvent{}).Where("case_id IN ?", ids).Order("incident_id").Limit(remaining).Pluck("incident_id", &incidents).Error; err != nil {
						return err
					}
					if len(incidents) > 0 {
						if err := tx.Where("id IN ?", incidents).Delete(&Incident{}).Error; err != nil {
							return err
						}
						if err := tx.Where("incident_id IN ?", incidents).Delete(&NotificationCaseEvent{}).Error; err != nil {
							return err
						}
						processed += len(incidents)
						return nil
					}
					if err := tx.Where("id IN ?", ids).Delete(&NotificationCase{}).Error; err != nil {
						return err
					}
					processed += len(ids)
				case "windows":
					var ids []string
					if err := q.Pluck("id", &ids).Error; err != nil {
						return err
					}
					if len(ids) > 0 {
						if err := tx.Where("id IN ?", ids).Delete(&HealthWindow{}).Error; err != nil {
							return err
						}
						processed += len(ids)
					}
				case "maintenance":
					var ids []uint64
					if err := q.Pluck("id", &ids).Error; err != nil {
						return err
					}
					if len(ids) > 0 {
						if err := tx.Where("id IN ?", ids).Delete(&MaintenanceRun{}).Error; err != nil {
							return err
						}
						processed += len(ids)
					}
				}
				return nil
			})
			if err != nil {
				return processed, err
			}
			if processed == beforeProcessed {
				break
			}
			remaining -= processed - beforeProcessed
		}
	}
	return processed, nil
}
