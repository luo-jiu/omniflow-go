package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

// HasLibraryObjectKey 防止旧公用对象接口访问已登记到资料库的对象，包括软删除和未记录 bucket 的旧对象。
func (r *NodeRepository) HasLibraryObjectKey(ctx context.Context, bucket, objectKey string) (bool, error) {
	q := r.query(ctx).StorageObject
	_, err := q.WithContext(ctx).Unscoped().Select(q.ID).
		Where(q.Bucket.In(bucket, ""), q.ObjectKey.Eq(objectKey)).First()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}
