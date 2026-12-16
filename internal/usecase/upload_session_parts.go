package usecase

import (
	"context"
	"fmt"
	"strings"

	domainsession "omniflow-go/internal/domain/uploadsession"
	"omniflow-go/internal/storage"
)

const (
	uploadMiB                        int64 = 1 << 20
	directUploadSingleThresholdBytes       = 16 * uploadMiB
	directUploadDefaultPartSizeBytes       = 16 * uploadMiB
	// S3 兼容端点的分片数量和单片大小上限。
	directUploadMaxParts         = 10_000
	directUploadMaxPartSizeBytes = 5 << 30
)

type uploadPlan struct {
	mode       string
	partSize   int64
	totalParts int
}

// 流在初始化时没有总长，合并前需与存储中的实际片号、长度和 ETag 全部匹配。
// 已合并的分片无法再列出，同一会话重试时只允许按最终对象的实际长度恢复。
func completeStreamingObject(ctx context.Context, store storage.ObjectStorage, session domainsession.UploadSession, parts []storage.MultipartUploadPart) error {
	stored, err := store.ListParts(ctx, session.StorageKey, session.MinioUploadID)
	if err != nil {
		return verifyUploadObjectSize(ctx, store, session, fmt.Errorf("list streaming parts: %w", err))
	}
	if len(stored) != len(parts) {
		return fmt.Errorf("%w: stored parts do not match streaming manifest", ErrInvalidArgument)
	}
	for i, part := range stored {
		want := parts[i]
		size := min(session.PartSize, session.FileSize-int64(i)*session.PartSize)
		tag := strings.Trim(strings.TrimSpace(part.ETag), "\"")
		if part.PartNumber != want.PartNumber || part.Size != size || tag == "" || tag != strings.Trim(want.ETag, "\"") {
			return fmt.Errorf("%w: stored streaming part %d does not match manifest", ErrInvalidArgument, want.PartNumber)
		}
	}
	return completeUploadObject(ctx, store, session, parts)
}

// 只有明确指定固定目标的流可以使用零长度哨兵，不能由零长度推断客户端意图或选择存储路由。
func planUploadSession(cmd InitUploadSessionCommand, chunkSize int64) (uploadPlan, error) {
	if !cmd.Streaming {
		return newUploadPlan(cmd.FileSize, chunkSize)
	}
	if cmd.FileSize != 0 || !cmd.StrictParent || cmd.ParentID == 0 || strings.TrimSpace(cmd.StorageProvider) == "" {
		return uploadPlan{}, fmt.Errorf("%w: streaming requires fileSize 0, strictParent, parentId and storageProvider", ErrInvalidArgument)
	}
	return uploadPlan{
		mode:     domainsession.ModeMultipart,
		partSize: min(max(chunkSize, directUploadDefaultPartSizeBytes), directUploadMaxPartSizeBytes),
	}, nil
}

// 流在完成前只有签名上限。实际片数必须等到完成时按最终字节数计算。
func signablePartLimit(session domainsession.UploadSession) (int, error) {
	if session.FileSize != 0 {
		return sessionPartCount(session)
	}
	if session.Mode != domainsession.ModeMultipart || !session.StrictParent || session.ParentID == 0 ||
		session.StorageProvider == "" || session.MinioUploadID == "" ||
		session.PartSize < directUploadDefaultPartSizeBytes || session.PartSize > directUploadMaxPartSizeBytes {
		return 0, fmt.Errorf("%w: invalid streaming upload session", ErrInvalidArgument)
	}
	return directUploadMaxParts, nil
}

// newUploadPlan 保留小文件单次 PUT。超大文件按 MiB 向上取整增大片长，避免传到一半才超出存储限制。
func newUploadPlan(fileSize, cfgChunkSize int64) (uploadPlan, error) {
	if fileSize <= 0 || fileSize > directUploadMaxPartSizeBytes*directUploadMaxParts {
		return uploadPlan{}, fmt.Errorf("%w: file size out of upload range", ErrInvalidArgument)
	}
	if fileSize <= directUploadSingleThresholdBytes {
		return uploadPlan{mode: domainsession.ModeSingle, partSize: fileSize, totalParts: 1}, nil
	}
	minPartSize := ((fileSize-1)/(directUploadMaxParts*uploadMiB) + 1) * uploadMiB
	partSize := max(cfgChunkSize, directUploadDefaultPartSizeBytes, minPartSize)
	partSize = min(partSize, directUploadMaxPartSizeBytes, fileSize)
	return uploadPlan{
		mode:       domainsession.ModeMultipart,
		partSize:   partSize,
		totalParts: int((fileSize-1)/partSize + 1),
	}, nil
}

// 已创建的会话始终按初始化时持久化的片长解释，不能用当前配置重新分片。
func sessionPartCount(session domainsession.UploadSession) (int, error) {
	if session.Mode == domainsession.ModeSingle {
		return 1, nil
	}
	if session.Mode != domainsession.ModeMultipart || session.FileSize <= 0 ||
		session.PartSize <= 0 || session.PartSize > directUploadMaxPartSizeBytes ||
		session.FileSize > session.PartSize*directUploadMaxParts {
		return 0, fmt.Errorf("%w: invalid upload session part plan", ErrInvalidArgument)
	}
	return int((session.FileSize-1)/session.PartSize + 1), nil
}

// normalizeCompletedParts 按编号一次性验证并排列分片，在认领操作和合并对象前拦住漏片、重片和越界。
func normalizeCompletedParts(session domainsession.UploadSession, parts []CompletedPart) ([]storage.MultipartUploadPart, error) {
	if session.Mode == domainsession.ModeSingle {
		return nil, nil
	}
	n, err := sessionPartCount(session)
	if err != nil {
		return nil, err
	}
	if len(parts) != n {
		return nil, fmt.Errorf("%w: expected %d completed parts, got %d", ErrInvalidArgument, n, len(parts))
	}
	ordered := make([]storage.MultipartUploadPart, n)
	for _, part := range parts {
		etag := strings.TrimSpace(part.ETag)
		if part.PartNumber < 1 || part.PartNumber > n || etag == "" {
			return nil, fmt.Errorf("%w: each completed part requires partNumber in 1..%d and etag", ErrInvalidArgument, n)
		}
		idx := part.PartNumber - 1
		if ordered[idx].PartNumber != 0 {
			return nil, fmt.Errorf("%w: duplicate completed part %d", ErrInvalidArgument, part.PartNumber)
		}
		ordered[idx] = storage.MultipartUploadPart{PartNumber: part.PartNumber, ETag: etag}
	}
	return ordered, nil
}
