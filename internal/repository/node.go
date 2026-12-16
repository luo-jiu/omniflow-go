package repository

import (
	nodepg "omniflow-go/internal/repository/postgres/impl/node"

	"gorm.io/gorm"
)

type NodeRepository = nodepg.NodeRepository
type NodePathItem = nodepg.NodePathItem
type DeleteNodeTreeResult = nodepg.DeleteNodeTreeResult
type CreateNodeInput = nodepg.CreateNodeInput
type MoveNodeInput = nodepg.MoveNodeInput
type SortChildrenInput = nodepg.SortChildrenInput
type SearchNodesInput = nodepg.SearchNodesInput
type ReplaceFileStorageInput = nodepg.ReplaceFileStorageInput

func NewNodeRepository(db *gorm.DB) *NodeRepository {
	return nodepg.NewNodeRepository(db)
}
