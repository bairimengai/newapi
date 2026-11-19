package router

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/linemanager"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

func SetRouter(router *gin.Engine, assets WebAssets) {
	if linemanager.ControlOnly() {
		router.Use(func(c *gin.Context) {
			path := c.Request.URL.Path
			if !strings.HasPrefix(path, "/api/") && (c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead || strings.EqualFold(c.GetHeader("Upgrade"), "websocket") || strings.HasPrefix(path, "/v1") || strings.HasPrefix(path, "/pg/")) {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "This process handles control operations; use a gateway endpoint for inference", "type": "control_only"}})
				return
			}
			c.Next()
		})
	}
	SetApiRouter(router)
	SetDashboardRouter(router)
	if !linemanager.ControlOnly() {
		SetRelayRouter(router)
		SetTaskPluginProtocolRouter(router)
		SetVideoRouter(router)
		SetTaskRouter(router)
	}
	var pluginDispatcher gin.HandlerFunc = func(c *gin.Context) {}
	if !linemanager.ControlOnly() {
		pluginDispatcher = SetPluginRouter(router)
	}
	frontendBaseUrl := os.Getenv("FRONTEND_BASE_URL")
	if common.IsMasterNode && frontendBaseUrl != "" {
		frontendBaseUrl = ""
		common.SysLog(common.LogText("FRONTEND_BASE_URL is ignored on master node"))
	}
	if frontendBaseUrl == "" {
		SetWebRouter(router, assets, pluginDispatcher)
	} else {
		frontendBaseUrl = strings.TrimSuffix(frontendBaseUrl, "/")
		router.NoRoute(
			pluginDispatcher,
			middleware.RouteTag("web"),
			middleware.AccessTokenAudit(),
			func(c *gin.Context) {
				c.Redirect(http.StatusMovedPermanently, fmt.Sprintf("%s%s", frontendBaseUrl, c.Request.RequestURI))
			},
		)
	}
}
