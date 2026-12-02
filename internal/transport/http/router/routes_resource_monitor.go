package router

import (
	"omniflow-go/internal/transport/http/handler"

	"github.com/gin-gonic/gin"
)

func registerResourceMonitorRoutes(api *gin.RouterGroup, h *handler.ResourceMonitorHandler) {
	api.GET("/libraries/:libraryId/overview", h.LibraryOverview)
	group := api.Group("/resource-monitor")
	group.GET("/snapshot", h.Snapshot)
	group.GET("/distribution", h.Distribution)
	group.GET("/probes", h.Probes)
	group.GET("/breakdown", h.Breakdown)
	group.GET("/dashboard", h.Dashboard)
	group.POST("/samples", h.CaptureSample)
}
