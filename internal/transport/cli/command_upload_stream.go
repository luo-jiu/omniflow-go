package cli

import (
	"bytes"
	"context"
	"io"
)

// 标准输入不可回放。只保留当前片，收到 ETag 后才能复用缓冲区。远端布局不能触发任意大小的分配。
const maxCLIStreamPartBytes = 256 << 20

func (s uploadFileSource) uploadStream(ctx context.Context, input io.Reader, progress *uploadProgressPrinter) ([]UploadCompletedPart, int64, error) {
	plan := s.plan
	if !plan.Streaming || plan.Mode != "multipart" || plan.TotalParts != 0 || plan.PartSize <= 0 || plan.PartSize > maxCLIStreamPartBytes {
		return nil, 0, cliMessageError{key: "error.uploadInvalidPlan"}
	}
	if closer, ok := input.(io.Closer); ok {
		stop := context.AfterFunc(ctx, func() { _ = closer.Close() })
		defer stop()
	}
	buf := make([]byte, plan.PartSize)
	var parts []UploadCompletedPart
	var size int64
	for part := 1; ; part++ {
		dst := buf
		if part > maxUploadParts {
			// 整片结尾可能恰好是流末尾。只探测一个字节，不再整片读取。
			dst = buf[:1]
		}
		n, err := readUploadChunk(ctx, input, dst)
		if err != nil {
			return nil, 0, cliMessageError{key: "error.uploadStreamRead", cause: err}
		}
		if n == 0 {
			if size == 0 {
				return nil, 0, cliMessageError{key: "error.uploadStreamEmpty"}
			}
			break
		}
		if part > maxUploadParts {
			return nil, 0, cliMessageError{key: "error.uploadStreamLimit"}
		}
		urls, err := s.sign(ctx, part, part)
		if err != nil {
			return nil, 0, err
		}
		s.file = bytes.NewReader(buf[:n])
		tag, err := s.sendPart(ctx, part, urls[part], 0, int64(n))
		if err != nil {
			return nil, 0, cliMessageError{key: "error.uploadPart", args: messageArgs{"part": part}, cause: err}
		}
		size += int64(n)
		parts = append(parts, UploadCompletedPart{PartNumber: part, ETag: tag})
		if progress != nil {
			progress.add(int64(n))
		}
		if n < len(buf) {
			break
		}
	}
	return parts, size, nil
}

// 仅正常 EOF 可以结束流。源端主动报告的 ErrUnexpectedEOF 必须中止，不能当成短末片。
func readUploadChunk(ctx context.Context, input io.Reader, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		count, err := input.Read(buf[n:])
		n += count
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
		if count == 0 {
			return 0, io.ErrNoProgress
		}
	}
	return n, nil
}
