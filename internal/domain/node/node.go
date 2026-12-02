package node

import "time"

type Type string

const (
	TypeDirectory Type = "dir"
	TypeFile      Type = "file"
)

type Node struct {
	ID                   uint64    `json:"id"`
	Name                 string    `json:"name"`
	Type                 Type      `json:"type"`
	ParentID             uint64    `json:"parentId"`
	LibraryID            uint64    `json:"libraryId"`
	Ext                  string    `json:"ext,omitempty"`
	MIMEType             string    `json:"mimeType,omitempty"`
	FileSize             int64     `json:"fileSize,omitempty"`
	StorageKey           string    `json:"storageKey,omitempty"`
	StorageProvider      string    `json:"storageProvider,omitempty"`
	StorageProviderType  string    `json:"storageProviderType,omitempty"`
	StorageProviderLabel string    `json:"storageProviderLabel,omitempty"`
	StorageEndpoint      string    `json:"storageEndpoint,omitempty"`
	StorageBucket        string    `json:"storageBucket,omitempty"`
	BuiltInType          string    `json:"builtInType,omitempty"`
	ArchiveMode          int       `json:"archiveMode,omitempty"`
	ViewMeta             string    `json:"viewMeta,omitempty"`
	CreatedAt            time.Time `json:"-"`
	UpdatedAt            time.Time `json:"-"`

	// 存在有效的逻辑文件大小记录。详情据此区分空文件和早期缺失元数据的节点。
	FileSizeKnown bool `json:"-"`
	// 详情兼容旧数据时，标明桶名取自当前配置而非已记录的对象位置。
	StorageBucketInferred bool `json:"storageBucketInferred,omitempty"`
}

type RecycleItem struct {
	ID                     uint64                   `json:"id"`
	Name                   string                   `json:"name"`
	Ext                    string                   `json:"ext,omitempty"`
	MIMEType               string                   `json:"mimeType,omitempty"`
	FileSize               int64                    `json:"fileSize,omitempty"`
	StorageKey             string                   `json:"storageKey,omitempty"`
	StorageProvider        string                   `json:"storageProvider,omitempty"`
	StorageProviderType    string                   `json:"storageProviderType,omitempty"`
	StorageProviderLabel   string                   `json:"storageProviderLabel,omitempty"`
	StorageEndpoint        string                   `json:"storageEndpoint,omitempty"`
	StorageBucket          string                   `json:"storageBucket,omitempty"`
	StorageLocations       []RecycleStorageLocation `json:"storageLocations,omitempty"`
	Type                   Type                     `json:"type"`
	ParentID               uint64                   `json:"parentId"`
	LibraryID              uint64                   `json:"libraryId"`
	DeletedAt              time.Time                `json:"deletedAt"`
	DeletedDescendantCount int                      `json:"deletedDescendantCount,omitempty"`
}

type RecycleStorageLocation struct {
	StorageProvider      string `json:"storageProvider,omitempty"`
	StorageProviderType  string `json:"storageProviderType,omitempty"`
	StorageProviderLabel string `json:"storageProviderLabel,omitempty"`
	StorageEndpoint      string `json:"storageEndpoint,omitempty"`
	StorageBucket        string `json:"storageBucket,omitempty"`
	FileCount            int    `json:"fileCount,omitempty"`
}
