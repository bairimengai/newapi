package linemanager

import (
	"github.com/gin-gonic/gin"
	"local/newapi/routekit"
	"time"
)

// Final trace quality counts each completed user request once, including retries.
func operationsWindowHTTP(c *gin.Context) {
	line, alias := c.Query("line_id"), c.Query("alias")
	cfg := Default.Snapshot().Config
	policy := cfg.PolicyFor(routekit.Target{LineID: line, Alias: alias}).Health
	limit := policy.MaxSamples
	if limit == 0 {
		limit = max(100, policy.MinSamples)
	}
	var outcomes []string
	err := Default.db.WithContext(c.Request.Context()).Model(&Trace{}).Where("line_id = ? AND alias = ? AND created_at >= ? AND quality IN ?", line, alias, time.Now().Unix()-int64(policy.WindowSeconds), []string{"success", "failure"}).Order("created_at DESC, id DESC").Limit(limit).Pluck("quality", &outcomes).Error
	if err != nil {
		fail(c, err)
		return
	}
	failures := 0
	for _, outcome := range outcomes {
		if outcome == "failure" {
			failures++
		}
	}
	ok(c, gin.H{"samples": len(outcomes), "failures": failures})
}
