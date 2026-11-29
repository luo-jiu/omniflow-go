package tag

import "time"

const (
	UsageContent   = "content"
	UsageFileLabel = "file_label"
)

type Tag struct {
	ID           uint64     `json:"id"`
	LibraryID    *uint64    `json:"libraryId"`
	Deleted      bool       `json:"deleted"`
	Legacy       bool       `json:"legacy"`
	Name         string     `json:"name"`
	Type         string     `json:"type"`
	Scope        string     `json:"scope"`
	Dimension    string     `json:"dimension"`
	Usage        string     `json:"usage,omitempty"`
	PresetKey    *string    `json:"presetKey,omitempty"`
	ResourceKind *string    `json:"resourceKind"`
	TargetKinds  []string   `json:"targetKinds"`
	TargetKey    *string    `json:"targetKey"`
	OwnerUserID  *uint64    `json:"ownerUserId"`
	Color        string     `json:"color"`
	TextColor    *string    `json:"textColor"`
	SortOrder    int        `json:"sortOrder"`
	Enabled      int        `json:"enabled"`
	Description  *string    `json:"description"`
	CreatedAt    *time.Time `json:"createdAt"`
	UpdatedAt    *time.Time `json:"updatedAt"`
}

// FileLabelBadge 是目录树所需的标签公开字段。
type FileLabelBadge struct {
	ID        uint64  `json:"id"`
	Name      string  `json:"name"`
	Color     string  `json:"color"`
	Enabled   int     `json:"enabled"`
	PresetKey *string `json:"presetKey,omitempty"`
}

// NodeFileLabels 按节点聚合当前仍有效的文件标签定义。
type NodeFileLabels struct {
	NodeID uint64           `json:"nodeId"`
	Tags   []FileLabelBadge `json:"tags"`
}

// FileLabelBadges 返回所给节点中带文件标签的记录。
type FileLabelBadges struct {
	Entries []NodeFileLabels `json:"entries"`
}

// Page 是服务端完成筛选后的有界标签页。
type Page struct {
	Entries    []Tag  `json:"entries"`
	HasMore    bool   `json:"hasMore"`
	NextCursor string `json:"nextCursor,omitempty"`
}
