package usecase

import (
	"fmt"
	"io"
	"time"
)

const migrationProgressInterval = 2 * time.Second

// migrationProgressReader 统计交给目标上传器的字节，目标校验和引用切换成功后才补足文件大小。
type migrationProgressReader struct {
	source     io.Reader
	size       int64
	read       int64
	reported   int64
	lastReport time.Time
	record     func(int64) error
	reportErr  error
}

func newMigrationProgressReader(source io.Reader, size int64, record func(int64) error) *migrationProgressReader {
	return &migrationProgressReader{source: source, size: size, record: record, lastReport: time.Now()}
}

func (r *migrationProgressReader) Read(buf []byte) (int, error) {
	if r.reportErr != nil {
		return 0, r.reportErr
	}
	// 仅累计先前成功交给上传器的数据。即使存储 SDK 在出错后再次读，也不能重复记同一增量。
	progress := min(r.read, r.size-1)
	if progress > r.reported && time.Since(r.lastReport) >= migrationProgressInterval {
		if err := r.record(progress - r.reported); err != nil {
			r.reportErr = fmt.Errorf("record migration progress: %w", err)
			return 0, r.reportErr
		}
		r.reported = progress
		r.lastReport = time.Now()
	}
	n, err := r.source.Read(buf)
	r.read += int64(n)
	return n, err
}
