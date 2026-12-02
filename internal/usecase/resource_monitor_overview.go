package usecase

import (
	"context"
	"errors"

	"omniflow-go/internal/actor"
	domain "omniflow-go/internal/domain/resourcemonitor"
)

type monitorBucket struct{ provider, bucket string }

// LibraryOverview 汇总单库对象分布，仅探测该库有记录且仍与配置匹配的桶。
func (u *ResourceMonitorUseCase) LibraryOverview(ctx context.Context, principal actor.Actor, libraryID uint64) (domain.LibraryOverview, error) {
	if libraryID == 0 {
		return domain.LibraryOverview{}, ErrInvalidArgument
	}
	snapshot, err := u.Distribution(ctx, principal, ResourceMonitorSnapshotOptions{LibraryID: libraryID})
	if err != nil {
		return domain.LibraryOverview{}, err
	}
	if snapshot.DistributionError != "" {
		return domain.LibraryOverview{}, errors.New("无法读取仓库用量：" + snapshot.DistributionError)
	}
	statuses := make(map[monitorBucket]domain.ProbeStatus, len(snapshot.Storage))
	for _, row := range snapshot.Storage {
		statuses[monitorBucket{row.Provider, row.Bucket}] = domain.ProbeStatusUnknown
	}
	include := func(alias, bucket string) bool {
		_, recorded := statuses[monitorBucket{alias, bucket}]
		return recorded
	}
	for _, probe := range u.objectStorageProbeTargets(ctx, snapshot.GeneratedAt, "", include) {
		statuses[monitorBucket{probe.Provider, probe.Bucket}] = probe.Status
	}
	if err := ctx.Err(); err != nil {
		return domain.LibraryOverview{}, err
	}

	result := domain.LibraryOverview{
		LibraryID: libraryID, GeneratedAt: snapshot.GeneratedAt,
		PhysicalBytes: snapshot.Summary.PhysicalBytes, FileCount: snapshot.Summary.VisibleFileRefCount,
		Buckets: make([]domain.LibraryBucketUsage, 0, len(snapshot.Storage)),
	}
	for _, row := range snapshot.Storage {
		status := statuses[monitorBucket{row.Provider, row.Bucket}]
		result.Buckets = append(result.Buckets, domain.LibraryBucketUsage{
			Provider: row.Provider, Bucket: row.Bucket, PhysicalBytes: row.PhysicalBytes,
			FileCount: row.VisibleFileRefCount, Percent: row.Percent, Status: status,
		})
		switch status {
		case domain.ProbeStatusError:
			result.UnreachableFileCount += row.VisibleFileRefCount
		case domain.ProbeStatusUnknown:
			result.UnknownFileCount += row.VisibleFileRefCount
		}
	}
	return result, nil
}
