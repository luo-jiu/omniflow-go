package router

import (
	"strings"

	"omniflow-go/internal/transport/http/handler"
	"omniflow-go/internal/transport/http/middleware"

	"github.com/gin-gonic/gin"
)

func registerDirectoryRoutes(api *gin.RouterGroup, directoryHandler *handler.DirectoryHandler) {
	api.GET("/nodes/:nodeId/library/:libraryId/thumbnail", directoryHandler.GetFileThumbnail)
	api.PUT("/nodes/:nodeId/content", directoryHandler.UpdateFileContent)
	api.PUT("/nodes/:nodeId/content/conditional", directoryHandler.UpdateFileContentConditional)
	api.GET("/directory/link", directoryHandler.GetFileLink)
	api.POST("/directory/links/batch", directoryHandler.BatchGetFileLinks)
	contentPath := strings.TrimPrefix(middleware.DirectoryContentPath, api.BasePath())
	api.GET(contentPath, directoryHandler.ServeDirectoryContent)
	api.HEAD(contentPath, directoryHandler.ServeDirectoryContent)
	api.OPTIONS(contentPath, directoryHandler.ServeDirectoryContent)
}
