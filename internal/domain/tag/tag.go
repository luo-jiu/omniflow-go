package tag

import "time"

type Tag struct {
	ID           uint64     `json:"id"`
	LibraryID    *uint64    `json:"libraryId"`
	Deleted      bool       `json:"deleted"`
	Legacy       bool       `json:"legacy"`
	Name         string     `json:"name"`
	Type         string     `json:"type"`
	Scope        string     `json:"scope"`
	Dimension    string     `json:"dimension"`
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

// Page 是服务端完成筛选后的有界标签页。
type Page struct {
	Entries    []Tag  `json:"entries"`
	HasMore    bool   `json:"hasMore"`
	NextCursor string `json:"nextCursor,omitempty"`
}
