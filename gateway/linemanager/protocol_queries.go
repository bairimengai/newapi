package linemanager

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ProtocolTaskStatusHTTP joins the native authoritative task outcome to a
// managed request. It never polls providers or returns payloads, asset URLs,
// credentials, or task private data. The caller must use the admin route group.
func (m *Manager) ProtocolTaskStatusHTTP(c *gin.Context) {
	var trace Trace
	if err := m.db.WithContext(c.Request.Context()).Select("id", "user_id").First(&trace, "id = ?", c.Param("id")).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "request not found"})
			return
		}
		fail(c, errors.New("request diagnostics unavailable"))
		return
	}
	var attempts []AttemptRecord
	if err := m.db.WithContext(c.Request.Context()).Where("trace_id = ? AND protocol = ? AND task_id <> ?", trace.ID, "task", "").Order("number ASC").Limit(100).Find(&attempts).Error; err != nil {
		fail(c, errors.New("task diagnostics unavailable"))
		return
	}
	results := make([]gin.H, 0, len(attempts))
	for _, attempt := range attempts {
		var task model.Task
		err := model.DB.WithContext(c.Request.Context()).Select("task_id", "status", "progress", "submit_time", "start_time", "finish_time", "quota").Where("task_id = ? AND user_id = ? AND channel_id = ?", attempt.TaskID, trace.UserID, attempt.ChannelID).First(&task).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			fail(c, errors.New("native task status unavailable"))
			return
		}
		row := gin.H{"attempt": attempt.Number, "task_id": attempt.TaskID, "submission_state": attempt.ResultState, "available": err == nil}
		if err == nil {
			row["status"], row["progress"] = task.Status, task.Progress
			row["submit_time"], row["start_time"], row["finish_time"] = task.SubmitTime, task.StartTime, task.FinishTime
			row["native_quota"] = task.Quota
			row["terminal"] = task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
		}
		results = append(results, row)
	}
	ok(c, gin.H{"items": results, "source": "native_task_database", "submission_is_not_completion": true})
}
