package router

import (
	"omniflow-go/internal/transport/http/handler"

	"github.com/gin-gonic/gin"
)

func registerNodeRoutes(api *gin.RouterGroup, nodeHandler *handler.NodeHandler) {
	// 节点资源
	api.POST("/nodes", nodeHandler.CreateNode)
	api.POST("/nodes/:nodeId/copy", nodeHandler.CopyNode)
	api.GET("/copy-tasks/:operationId", nodeHandler.GetCopyTask)
	api.GET("/copy-tasks", nodeHandler.ListCopyTasks)
	api.POST("/nodes/search", nodeHandler.SearchNodes)
	api.POST("/nodes/metadata/query", nodeHandler.BrowseMetadata)
	api.POST("/nodes/rename/batch/conditional", nodeHandler.RenameNodesConditional)
	api.GET("/nodes/rename/batch/status", nodeHandler.RenameNodesStatus)
	api.GET("/nodes/library/:libraryId/root", nodeHandler.GetLibraryRootNodeID)
	api.GET("/nodes/:nodeId", nodeHandler.GetNodeDetail)
	api.GET("/nodes/:nodeId/tags", nodeHandler.ReadNodeTags)
	api.PATCH("/nodes/:nodeId/tags", nodeHandler.UpdateNodeTags)
	api.GET("/nodes/:nodeId/descendants", nodeHandler.GetAllDescendants)
	api.GET("/nodes/:nodeId/children", nodeHandler.GetDirectChildren)
	api.PATCH("/nodes/:nodeId/children/sort", nodeHandler.SortChildren)
	api.GET("/nodes/:nodeId/archive/cards", nodeHandler.GetArchiveCards)
	api.GET("/nodes/:nodeId/ancestors", nodeHandler.GetAncestors)
	api.GET("/nodes/:nodeId/path", nodeHandler.GetFullPath)
	api.PUT("/nodes/:nodeId", nodeHandler.UpdateNode)
	api.PATCH("/nodes/:nodeId/rename", nodeHandler.Rename)
	api.PATCH("/nodes", nodeHandler.ReorderNode)
	api.PATCH("/nodes/move/batch", nodeHandler.MoveNodesBatch)
	api.PATCH("/nodes/:nodeId/comic/sort-by-name", nodeHandler.SortComicChildrenByName)
	api.PATCH("/nodes/:nodeId/archive/built-in-type/batch-set", nodeHandler.BatchSetArchiveChildrenBuiltInType)
	api.DELETE("/nodes/:nodeId/library/:libraryId", nodeHandler.DeleteNodeAndChildren)
	api.GET("/nodes/recycle/library/:libraryId", nodeHandler.GetRecycleBinItems)
	api.DELETE("/nodes/recycle/library/:libraryId/clear", nodeHandler.ClearRecycleBin)
	api.PATCH("/nodes/:nodeId/library/:libraryId/restore", nodeHandler.RestoreNodeAndChildren)
	api.DELETE("/nodes/:nodeId/library/:libraryId/hard", nodeHandler.HardDeleteNodeAndChildren)
}
