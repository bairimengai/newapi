package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service/conversationlog"
	"github.com/gin-gonic/gin"
)

func ConversationLog(c *gin.Context) {
	id := c.Query("request_id")
	if len(id) == 0 || len(id) > 128 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request ID"))
		return
	}
	if c.Request.Method == http.MethodDelete {
		if err := conversationlog.Clear(c.Request.Context(), id); err != nil {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Conversation log unavailable"))
			return
		}
		common.ApiSuccess(c, nil)
		return
	}
	rows, err := conversationlog.Lookup(c.Request.Context(), id)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Conversation log unavailable"))
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": conversationlog.Enabled(), "attempts": rows})
}
