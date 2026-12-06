package repository

import (
	"context"

	"omniflow-go/internal/repository/postgres/model"
	"omniflow-go/internal/storage"
)

func (r *NodeRepository) FindStorageOrphans(ctx context.Context, libraryID uint64, provider string, maxBytes int64, imageFirst bool, objectID int64) ([]storage.RecoveryObject, error) {
	// All node_files references count, including nodes in the recycle bin.
	db := r.dbWithContext(ctx).Model(&model.StorageObject{}).
		Select("id, provider, bucket, object_key, version_id, etag, checksum_sha256, content_length").
		Where("library_id = ? AND content_length BETWEEN 1 AND ?", libraryID, maxBytes).
		Where("NOT EXISTS (SELECT 1 FROM node_files f WHERE f.storage_object_id = storage_objects.id)").
		Where("NOT EXISTS (SELECT 1 FROM upload_sessions u WHERE u.library_id = storage_objects.library_id AND u.storage_key = storage_objects.object_key AND u.status = 'pending' AND u.expires_at > CURRENT_TIMESTAMP)")
	if provider != "" {
		db = db.Where("provider = ?", provider)
	}
	if objectID != 0 {
		db = db.Where("id = ?", objectID)
	}
	if imageFirst {
		db = db.Order("CASE WHEN lower(content_type) IN ('image/png','image/jpeg','image/gif','image/webp') OR lower(object_key) ~ '[.](png|jpe?g|gif|webp)$' THEN 0 ELSE 1 END")
	}
	var objects []storage.RecoveryObject
	err := db.Order("content_length ASC, id ASC").Limit(64).Find(&objects).Error
	return objects, err
}
