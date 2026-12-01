package router

import (
	"omniflow-go/internal/transport/http/handler"

	"github.com/gin-gonic/gin"
)

func registerLibraryRoutes(api *gin.RouterGroup, libraryHandler *handler.LibraryHandler) {
	// 资料库
	api.GET("/libraries/scroll", libraryHandler.Scroll)
	api.GET("/libraries/:libraryId", libraryHandler.Get)
	api.GET("/libraries/:libraryId/tree-revision", libraryHandler.TreeRevision)
	api.GET("/libraries/:libraryId/access-lock", libraryHandler.AccessLockStatus)
	api.POST("/libraries/:libraryId/access-lock/challenge", libraryHandler.AccessLockChallenge)
	api.POST("/libraries/:libraryId/access-lock/verify", libraryHandler.AccessLockVerify)
	api.POST("/libraries/:libraryId/access-lock/renew", libraryHandler.AccessLockRenew)
	api.DELETE("/libraries/:libraryId/access-lock/unlock", libraryHandler.AccessLockRevoke)
	api.POST("/libraries", libraryHandler.Create)
	api.PUT("/libraries/:libraryId", libraryHandler.Update)
	api.DELETE("/libraries/:libraryId", libraryHandler.Delete)
}
