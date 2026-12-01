package library

type Library struct {
	ID           uint64 `json:"id"`
	UserID       uint64 `json:"userId"`
	Name         string `json:"name"`
	Starred      bool   `json:"starred"`
	AccessLocked bool   `json:"accessLocked"`
}

// TreeRevision 分别标识资料库的目录和标签变化，使用十进制字符串避免客户端精度损失。
type TreeRevision struct {
	TreeRevision  int64 `json:"treeRevision,string"`
	LabelRevision int64 `json:"labelRevision,string"`
}

// AccessLockPolicy is the private server-side definition of a library's access lock.
type AccessLockPolicy struct {
	OwnerID   uint64
	Version   int64
	PublicKey []byte
}
