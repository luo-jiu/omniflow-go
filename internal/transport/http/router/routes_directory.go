package router

import (
	"omniflow-go/internal/transport/http/handler"

	"github.com/gin-gonic/gin"
)

func registerDirectoryRoutes(api *gin.RouterGroup, directoryHandler *handler.DirectoryHandler) {
	api.GET("/nodes/:nodeId/library/:libraryId/thumbnail", directoryHandler.GetFileThumbnail)
	api.PUT("/nodes/:nodeId/content", directoryHandler.UpdateFileContent)
	api.PUT("/nodes/:nodeId/content/conditional", directoryHandler.UpdateFileContentConditional)
	api.GET("/directory/link", directoryHandler.GetFileLink)
	api.POST("/directory/links/batch", directoryHandler.BatchGetFileLinks)
}
