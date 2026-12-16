package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// CLI 以服务端返回的布局为准。每批至多四个并发 PUT，重试只处理失败的那一片。
const (
	presignBatchConcurrency = 4
	maxUploadParts          = 10000
)

type uploadFileSource struct {
	client      *Client
	plan        UploadInitResult
	file        io.ReaderAt
	size        int64
	contentType string
}

// 整次上传复用同一文件句柄，避免路径被替换后拼入另一份文件的分片。
func openUploadSource(path string) (*os.File, os.FileInfo, error) {
	if path == "" {
		return nil, nil, errors.New("`--file` is required")
	}
	stat, err := os.Stat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("stat upload file: %w", err)
	}
	if !stat.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("`--file` must be a regular file: %s", path)
	}
	if stat.Size() <= 0 {
		return nil, nil, fmt.Errorf("upload file is empty: %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open upload file: %w", err)
	}
	if err := verifyUploadSource(file, stat); err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, stat, nil
}

func verifyUploadSource(file *os.File, before os.FileInfo) error {
	after, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat upload file: %w", err)
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return cliMessageError{key: "error.uploadSourceChanged"}
	}
	return nil
}

func (s uploadFileSource) uploadAllParts(ctx context.Context, progress *uploadProgressPrinter) ([]UploadCompletedPart, error) {
	p := s.plan
	if p.UploadID == "" || p.Streaming || p.PartSize <= 0 || p.TotalParts <= 0 || p.TotalParts > maxUploadParts || s.size <= 0 ||
		(s.size-1)/p.PartSize+1 != int64(p.TotalParts) ||
		(p.Mode != "multipart" && (p.Mode != "single" || p.PartSize != s.size)) {
		return nil, cliMessageError{key: "error.uploadInvalidPlan"}
	}
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	parts := make([]UploadCompletedPart, p.TotalParts)
	for first := 1; first <= p.TotalParts; first += presignBatchConcurrency {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		last := min(first+presignBatchConcurrency-1, p.TotalParts)
		urls, err := s.sign(ctx, first, last)
		if err != nil {
			return nil, err
		}
		var wg sync.WaitGroup
		for part := first; part <= last; part++ {
			wg.Go(func() {
				offset := int64(part-1) * p.PartSize
				length := min(p.PartSize, s.size-offset)
				etag, err := s.sendPart(ctx, part, urls[part], offset, length)
				if err != nil {
					fail(cliMessageError{key: "error.uploadPart", args: messageArgs{"part": part}, cause: err})
					return
				}
				parts[part-1] = UploadCompletedPart{PartNumber: part, ETag: etag}
				if progress != nil {
					progress.add(length)
				}
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
	}
	if p.Mode == "single" {
		return nil, nil
	}
	return parts, nil
}

// 整批签名核对通过后才能启动 PUT，防止部分响应导致在途上传和清理并发。
func (s uploadFileSource) sign(ctx context.Context, first, last int) (map[int]string, error) {
	numbers := make([]int, last-first+1)
	for i := range numbers {
		numbers[i] = first + i
	}
	res, err := s.client.UploadSignParts(ctx, UploadSignPartsRequest{UploadID: s.plan.UploadID, PartNumbers: numbers})
	if err != nil {
		return nil, cliMessageError{key: "error.uploadSign", cause: err}
	}
	urls := make(map[int]string, len(numbers))
	for _, part := range res.Parts {
		if part.PartNumber < first || part.PartNumber > last || !validPresignedTarget(part.URL) || urls[part.PartNumber] != "" {
			return nil, cliMessageError{key: "error.uploadInvalidPlan"}
		}
		urls[part.PartNumber] = part.URL
	}
	if len(urls) != len(numbers) {
		return nil, cliMessageError{key: "error.uploadInvalidPlan"}
	}
	return urls, nil
}

// 每次重试重新签名，重建同一字节区间的流，不把整个分片载入内存。
func (s uploadFileSource) sendPart(ctx context.Context, part int, signedURL string, offset, length int64) (string, error) {
	const maxRetries = 2
	for attempt := 0; ; attempt++ {
		body := io.NewSectionReader(s.file, offset, length)
		etag, err := s.client.PresignedPut(ctx, signedURL, body, length, s.contentType)
		if err == nil {
			if etag == "" {
				return "", fmt.Errorf("server did not return ETag for part %d", part)
			}
			return etag, nil
		}
		var failure *presignedPutFailure
		if attempt >= maxRetries || !errors.As(err, &failure) || !failure.retryable() {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After((200 * time.Millisecond) << attempt):
		}
		urls, err := s.sign(ctx, part, part)
		if err != nil {
			return "", err
		}
		signedURL = urls[part]
	}
}
