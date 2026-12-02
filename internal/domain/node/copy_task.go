package node

import (
	"encoding/json"
	"time"
)

// CopyProgress 使用实际经过复制流的字节，以及成功写完的文件数。
type CopyProgress struct {
	DisplayName      string `json:"displayName"`
	TotalFiles       int    `json:"totalFiles"`
	CompletedFiles   int    `json:"completedFiles"`
	TotalBytes       int64  `json:"totalBytes"`
	TransferredBytes int64  `json:"transferredBytes"`
}

// CopyTask 持有一次有界复制的永久操作身份和同事务提交回执。
type CopyTask struct {
	ActorID         string `json:"-"`
	RequestHash     string `json:"-"`
	OperationID     string `json:"operationId"`
	SourceLibraryID uint64 `json:"sourceLibraryId"`
	TargetLibraryID uint64 `json:"targetLibraryId"`
	SourceNodeID    uint64 `json:"sourceNodeId"`
	ParentID        uint64 `json:"parentId"`
	State           string `json:"state"`
	CopyProgress
	Result       json.RawMessage `json:"result,omitempty"`
	ErrorMessage string          `json:"errorMessage,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
	FinishedAt   *time.Time      `json:"finishedAt,omitempty"`
}
