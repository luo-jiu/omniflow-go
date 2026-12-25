package router

import (
	"omniflow-go/internal/transport/http/handler"

	"github.com/gin-gonic/gin"
)

// registerUploadRoutes 挂载独立的空文件操作与直传会话端点。
func registerUploadRoutes(api *gin.RouterGroup, h *handler.UploadHandler) {
	api.POST("/nodes/empty-file", h.CreateEmptyFile)
	api.POST("/nodes/empty-file/status", h.ReconcileEmptyFile)

	g := api.Group("/upload")
	g.POST("/init", h.Init)
	g.POST("/parts/sign", h.SignParts)
	g.GET("/parts", h.ListParts)
	g.POST("/:uploadId/renew", h.Renew)
	g.POST("/complete", h.Complete)
	g.GET("/complete/status", h.ReconcileCompletion)
	g.DELETE("/:uploadId", h.Abort)
}
