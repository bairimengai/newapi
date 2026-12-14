package linemanager

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"local/newapi/healthkit"
)

type ProbeBatchInput struct {
	Target    *HealthEntity `json:"target,omitempty"`
	RequestID string        `json:"request_id"`
	Keys      []string      `json:"keys"`
	Mode      string        `json:"mode"`
	Reason    string        `json:"reason"`
}
type ProbeBatchAction struct {
	ID        uint64 `gorm:"primaryKey" json:"id"`
	BatchID   string `gorm:"size:100;index" json:"batch_id"`
	Actor     int    `json:"actor"`
	Action    string `gorm:"size:30" json:"action"`
	Reason    string `gorm:"type:text" json:"reason"`
	CreatedAt int64  `json:"created_at"`
}

func (ProbeBatchAction) TableName() string { return "line_manager_probe_batch_actions" }

func (m *Manager) createProbeBatch(input ProbeBatchInput, actor int) (ProbeBatch, []ProbeTask, error) {
	if input.Target != nil {
		if input.Target.LineID == "" || input.Target.Alias == "" || input.Target.Model == "" || input.Target.ChannelID <= 0 || input.Target.Scope != "route_candidate" || len(input.Keys) != 0 || input.Mode != "check" {
			return ProbeBatch{}, nil, errors.New("expected a single inspection candidate")
		}
		input.Keys = []string{input.Target.Key()}
	}
	if strings.TrimSpace(input.RequestID) == "" || len(input.RequestID) > 80 || len(input.Keys) < 1 || len(input.Keys) > 100 || strings.TrimSpace(input.Reason) == "" || len(input.Reason) > 1000 {
		return ProbeBatch{}, nil, errors.New("request_id, 1..100 state keys and a reason are required")
	}
	if input.Mode != "recovery" && input.Mode != "inspection" && input.Mode != "check" {
		return ProbeBatch{}, nil, errors.New("probe mode must be recovery or inspection")
	}
	input.Keys = append([]string(nil), input.Keys...)
	slices.Sort(input.Keys)
	if len(slices.Compact(append([]string(nil), input.Keys...))) != len(input.Keys) {
		return ProbeBatch{}, nil, errors.New("duplicate probe target")
	}
	data, _ := common.Marshal(input)
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(data))
	id := fmt.Sprintf("batch-%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s", actor, input.RequestID))))
	var existing ProbeBatch
	var tasks []ProbeTask
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := m.db.WithContext(ctx).First(&existing, "id = ?", id).Error
	if err == nil {
		if existing.Fingerprint != fingerprint {
			return ProbeBatch{}, nil, errors.New("request_id already used with different content")
		}
		err = m.db.WithContext(ctx).Where("batch_id = ?", id).Order("id").Find(&tasks).Error
		return existing, tasks, err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return ProbeBatch{}, nil, err
	}
	endHealth, healthErr := m.beginHealthChange()
	if healthErr != nil {
		return ProbeBatch{}, nil, healthErr
	}
	defer endHealth()
	m.mu.Lock()
	defer m.mu.Unlock()
	// Repeat after serializing local creation: concurrent HTTP retries with the
	// same idempotency key must see the same result, not a uniqueness error.
	err = m.db.WithContext(ctx).First(&existing, "id = ?", id).Error
	if err == nil {
		if existing.Fingerprint != fingerprint {
			return ProbeBatch{}, nil, errors.New("request_id already used with different content")
		}
		err = m.db.WithContext(ctx).Where("batch_id = ?", id).Order("id").Find(&tasks).Error
		return existing, tasks, err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return ProbeBatch{}, nil, err
	}
	now := time.Now()
	batch := ProbeBatch{ID: id, Actor: actor, Fingerprint: fingerprint, Mode: input.Mode, Status: "active", Revision: m.snapshot.Revision, CreatedAt: now.Unix(), UpdatedAt: now.Unix(), Total: len(input.Keys), Reason: safeIncidentText(input.Reason)}
	for i, key := range input.Keys {
		if len(key) > 240 {
			return ProbeBatch{}, nil, errors.New("invalid health key")
		}
		if input.Target != nil {
			if len(recoveryTargets(m.snapshot.Config, *input.Target, true)) != 1 {
				return ProbeBatch{}, nil, errors.New("candidate unavailable in configuration")
			}
			m.healthEntities[key] = *input.Target
		}
		if _, exists := m.states[key]; !exists && input.Target == nil {
			return ProbeBatch{}, nil, errors.New("probe target must be an existing health state")
		}
		entity, err := m.entityLocked(key)
		if err != nil {
			return ProbeBatch{}, nil, err
		}
		if err = m.ensureHealthLocked([]string{key}, now); err != nil {
			return ProbeBatch{}, nil, err
		}
		state := m.engine.Snapshot(key)
		if input.Mode == "recovery" && state.Phase != healthkit.Disabled && state.Phase != healthkit.Deprioritized {
			return ProbeBatch{}, nil, errors.New("recovery requires a disabled or deprioritized target")
		}
		targets := recoveryTargets(m.snapshot.Config, entity, input.Mode == "check")
		if len(targets) == 0 || recoveryPlan(targets) > 100000 {
			return ProbeBatch{}, nil, errors.New("target has no configured candidates or exceeds 100000 planned calls")
		}
		tasks = append(tasks, ProbeTask{ID: fmt.Sprintf("%s-%03d", id, i), BatchID: id, Mode: input.Mode, Key: key, Epoch: state.Epoch, Revision: m.snapshot.Revision, CreatedAt: now.Unix(), Status: "queued", Planned: recoveryPlan(targets)})
	}
	err = m.healthTransaction(func(tx *gorm.DB) error {
		if err := tx.Create(&batch).Error; err != nil {
			return err
		}
		if err := tx.Create(&tasks).Error; err != nil {
			return err
		}
		return tx.Create(&ProbeBatchAction{BatchID: id, Actor: actor, Action: "create", Reason: batch.Reason, CreatedAt: now.Unix()}).Error
	})
	return batch, tasks, err
}

func (m *Manager) controlProbeBatch(id, action, reason string, actor int) error {
	if strings.TrimSpace(reason) == "" || len(reason) > 1000 {
		return errors.New("batch action reason required")
	}
	wanted := ""
	switch action {
	case "pause":
		wanted = "paused"
	case "resume":
		wanted = "active"
	case "cancel":
		wanted = "cancelled"
	default:
		return errors.New("invalid batch action")
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		var batch ProbeBatch
		if err := tx.First(&batch, "id = ?", id).Error; err != nil {
			return err
		}
		if batch.Status == wanted {
			return nil
		}
		if batch.Status == "cancelled" || batch.Status == "completed" {
			return errors.New("finished batch cannot be restarted; create a new request_id")
		}
		if action == "resume" && batch.Status != "paused" {
			return errors.New("only paused batches can resume")
		}
		now := time.Now().Unix()
		values := map[string]any{"status": wanted, "updated_at": now}
		if wanted == "cancelled" {
			values["finished_at"] = now
		}
		result := tx.Model(&ProbeBatch{}).Where("id = ? AND status = ?", id, batch.Status).Updates(values)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		from, to := []string{"queued", "running"}, "paused"
		if action == "resume" {
			from, to = []string{"paused"}, "queued"
		}
		if action == "cancel" {
			from, to = []string{"queued", "running", "paused"}, "cancelled"
		}
		taskValues := map[string]any{"status": to, "reason": safeIncidentText(reason)}
		if action == "cancel" {
			taskValues["finished_at"] = now
		}
		if err := tx.Model(&ProbeTask{}).Where("batch_id = ? AND status IN ?", id, from).Updates(taskValues).Error; err != nil {
			return err
		}
		return tx.Create(&ProbeBatchAction{BatchID: id, Actor: actor, Action: action, Reason: safeIncidentText(reason), CreatedAt: now}).Error
	})
}

func (m *Manager) finishProbeBatches() error {
	return m.healthTransaction(func(tx *gorm.DB) error {
		// NOT EXISTS is supported on all supported SQL engines; the outer query
		// reads no columns from its own target table in a subquery.
		pending := tx.Model(&ProbeTask{}).Select("1").Where("line_manager_probe_tasks.batch_id = line_manager_probe_batches.id AND status IN ?", []string{"queued", "running", "paused"})
		return tx.Model(&ProbeBatch{}).Where("status = ?", "active").Where("NOT EXISTS (?)", pending).Updates(map[string]any{"status": "completed", "finished_at": time.Now().Unix(), "updated_at": time.Now().Unix()}).Error
	})
}

func (m *Manager) runProbeBatches(ctx context.Context, probe func(context.Context, int, string) healthkit.Evidence) {
	if ctx.Err() != nil {
		return
	}
	defer func() {
		if err := m.finishProbeBatches(); err != nil {
			common.SysError("line manager probe batches: " + err.Error())
		}
	}()
	var task ProbeTask
	dbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := m.db.WithContext(dbCtx).Where("status = ? AND batch_id <> ? AND next_run_at <= ?", "queued", "", time.Now().UnixMilli()).Order("last_slice_at, created_at, id").First(&task).Error
	cancel()
	if err != nil {
		return
	}
	claimed := false
	err = m.healthTransaction(func(tx *gorm.DB) error {
		var active int64
		if err := tx.Model(&ProbeBatch{}).Where("id = ? AND status = ?", task.BatchID, "active").Count(&active).Error; err != nil {
			return err
		}
		if active != 1 {
			return nil
		}
		result := tx.Model(&ProbeTask{}).Where("id = ? AND status = ?", task.ID, "queued").Updates(map[string]any{"status": "running", "controller_epoch": m.currentControllerEpoch()})
		claimed = result.RowsAffected == 1
		return result.Error
	})
	if err != nil || !claimed {
		return
	}
	task.Status = "running"
	snapshot := m.Snapshot()
	endHealth, healthErr := m.beginHealthChange()
	if healthErr != nil {
		_ = m.finishProbeSlice(task, "blocked", "shared health coordination unavailable")
		return
	}
	m.mu.Lock()
	entity, entityErr := m.entityLocked(task.Key)
	if entityErr == nil {
		entityErr = m.ensureHealthLocked([]string{task.Key}, time.Now())
	}
	state := m.engine.Snapshot(task.Key)
	m.mu.Unlock()
	endHealth()
	status, reason := "stale", "state epoch or configuration changed"
	if entityErr == nil && snapshot.Revision == task.Revision && state.Epoch == task.Epoch {
		status, reason = m.recoverTask(ctx, probe, snapshot, entity, state, recoveryTargets(snapshot.Config, entity, task.Mode == "check"), &task, true)
	}
	if err = m.finishProbeSlice(task, status, reason); err != nil {
		common.SysError("line manager batch task finish: " + err.Error())
	}
}

func (m *Manager) finishProbeSlice(task ProbeTask, status, reason string) error {
	finished, next := time.Now().Unix(), int64(0)
	if status == "queued" {
		finished = 0
		next = task.NextRunAt
	}
	return m.healthTransaction(func(tx *gorm.DB) error {
		return tx.Model(&ProbeTask{}).Where("id = ? AND status = ?", task.ID, "running").Updates(map[string]any{"status": status, "reason": reason, "finished_at": finished, "last_slice_at": time.Now().UnixMilli(), "next_run_at": next}).Error
	})
}

func probePage(c *gin.Context) (int, int, error) {
	page, size := 1, 20
	var err error
	if c.Query("page") != "" {
		page, err = strconv.Atoi(c.Query("page"))
		if err != nil {
			return 0, 0, errors.New("invalid page")
		}
	}
	if c.Query("page_size") != "" {
		size, err = strconv.Atoi(c.Query("page_size"))
		if err != nil {
			return 0, 0, errors.New("invalid page_size")
		}
	}
	if page < 1 || page > 1000000 || size < 1 || size > 200 {
		return 0, 0, errors.New("page must be 1..1000000; page_size 1..200")
	}
	return page, size, nil
}
func registerProbeBatchHTTP(group *gin.RouterGroup) {
	group.POST("/probes/batches", func(c *gin.Context) {
		var input ProbeBatchInput
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 32768), &input); err != nil {
			fail(c, err)
			return
		}
		batch, tasks, err := Default.createProbeBatch(input, c.GetInt("id"))
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"batch": batch, "tasks": tasks})
	})
	group.POST("/probes/batches/:id/actions", func(c *gin.Context) {
		var input struct {
			Action string `json:"action"`
			Reason string `json:"reason"`
		}
		if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input); err != nil {
			fail(c, err)
			return
		}
		if err := Default.controlProbeBatch(c.Param("id"), input.Action, input.Reason, c.GetInt("id")); err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"updated": true})
	})
	group.GET("/probes/batches", func(c *gin.Context) {
		page, size, err := probePage(c)
		if err != nil {
			fail(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		q := Default.db.WithContext(ctx).Model(&ProbeBatch{})
		if status := c.Query("status"); status != "" {
			q = q.Where("status = ?", status)
		}
		var total int64
		var rows []ProbeBatch
		if err = q.Count(&total).Error; err == nil {
			err = q.Order("created_at DESC, id DESC").Offset((page - 1) * size).Limit(size).Find(&rows).Error
		}
		if err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"items": rows, "total": total, "page": page, "page_size": size})
	})
	group.GET("/probes/batches/:id", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		db := Default.db.WithContext(ctx)
		var batch ProbeBatch
		var tasks []ProbeTask
		var actions []ProbeBatchAction
		if err := db.First(&batch, "id = ?", c.Param("id")).Error; err != nil {
			fail(c, err)
			return
		}
		if err := db.Where("batch_id = ?", batch.ID).Order("id").Find(&tasks).Error; err != nil {
			fail(c, err)
			return
		}
		if err := db.Where("batch_id = ?", batch.ID).Order("id DESC").Limit(200).Find(&actions).Error; err != nil {
			fail(c, err)
			return
		}
		ok(c, gin.H{"batch": batch, "tasks": tasks, "actions": actions})
	})
}
