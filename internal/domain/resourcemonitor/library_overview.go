package resourcemonitor

import "time"

// LibraryOverview 汇总单个资料库的已记录对象占用和存储连通性。
type LibraryOverview struct {
	LibraryID            uint64               `json:"libraryId"`
	GeneratedAt          time.Time            `json:"generatedAt"`
	PhysicalBytes        int64                `json:"physicalBytes"`
	FileCount            int64                `json:"fileCount"`
	UnreachableFileCount int64                `json:"unreachableFileCount"`
	UnknownFileCount     int64                `json:"unknownFileCount"`
	Buckets              []LibraryBucketUsage `json:"buckets"`
}

// LibraryBucketUsage 的占比以本库全部已记录对象字节为分母，文件数只含可见引用。
type LibraryBucketUsage struct {
	Provider      string      `json:"provider"`
	Bucket        string      `json:"bucket"`
	PhysicalBytes int64       `json:"physicalBytes"`
	FileCount     int64       `json:"fileCount"`
	Percent       float64     `json:"percent"`
	Status        ProbeStatus `json:"status"`
}
