package storage

// MountedCleanupObject 对应核对目录中的一项。Shared 保护仍被其他节点使用的登记行，
// KeepBytes 保护可能由其他登记行共用的物理定位。
type MountedCleanupObject struct {
	RecoveryObject
	NodeID    uint64
	Shared    bool
	KeepBytes bool
}

// MountedCleanupTicket 随待清理的本地登记行保存，以便中断后按原批次继续。
type MountedCleanupTicket struct {
	FolderID        uint64 `json:"folderId"`
	Plan            string `json:"plan"`
	DeleteBytesFrom string `json:"deleteBytesFrom"`
	KeepBytesFrom   string `json:"keepBytesFrom"`
	StorageBinding  string `json:"storageBinding"`
}
