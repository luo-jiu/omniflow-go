-- 库标签复用现有定义和绑定，历史标签继续作为内容标签。
BEGIN;

ALTER TABLE tags
  ADD COLUMN IF NOT EXISTS usage varchar(16) NOT NULL DEFAULT 'content',
  ADD COLUMN IF NOT EXISTS preset_key varchar(16);

ALTER TABLE tags DROP CONSTRAINT IF EXISTS chk_tags_usage;
ALTER TABLE tags ADD CONSTRAINT chk_tags_usage CHECK (
  usage = 'content' OR (usage = 'file_label' AND library_id IS NOT NULL AND scope = 'resource')
);
ALTER TABLE tags DROP CONSTRAINT IF EXISTS chk_tags_preset_key;
ALTER TABLE tags ADD CONSTRAINT chk_tags_preset_key CHECK (
  preset_key IS NULL OR (
    usage = 'file_label' AND preset_key IN ('red', 'orange', 'yellow', 'green', 'blue', 'indigo', 'violet')
  )
);

DROP INDEX IF EXISTS uq_tags_library_dimension_name_live;
CREATE UNIQUE INDEX IF NOT EXISTS uq_tags_library_usage_dimension_name_live
  ON tags (library_id, usage, dimension, normalized_name, (preset_key IS NOT NULL))
  WHERE deleted_at IS NULL AND library_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_tags_library_preset
  ON tags (library_id, preset_key)
  WHERE preset_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tags_library_usage_id_live
  ON tags (library_id, usage, id)
  WHERE deleted_at IS NULL AND library_id IS NOT NULL;

COMMIT;
