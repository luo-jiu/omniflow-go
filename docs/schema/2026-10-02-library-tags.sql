-- 库标签迁移。执行前备份所选库的标签定义、关系和节点 metadata。
-- 用法：psql -v ON_ERROR_STOP=1 -v library_id=<非首个资料库 ID> -f 本文件
-- 表结构为全局变更；数据只迁移显式选定的非首个资料库。
BEGIN;
SELECT set_config('omniflow.tag_migration_library_id', :'library_id', true);

ALTER TABLE tags
  ADD COLUMN IF NOT EXISTS library_id bigint REFERENCES libraries(id),
  ADD COLUMN IF NOT EXISTS normalized_name varchar(64) NOT NULL DEFAULT '';

ALTER TABLE tags DROP CONSTRAINT IF EXISTS chk_tags_dimension;
ALTER TABLE tags ADD CONSTRAINT chk_tags_dimension
  CHECK (btrim(dimension) <> '' AND char_length(dimension) <= 64);
ALTER TABLE tags DROP CONSTRAINT IF EXISTS chk_tags_library_name;
ALTER TABLE tags ADD CONSTRAINT chk_tags_library_name
  CHECK (library_id IS NULL OR (scope = 'resource' AND normalized_name <> ''));

-- 数据库是名称归一的唯一实现，避免 Go 与 PostgreSQL 的 Unicode 大小写规则漂移。
CREATE OR REPLACE FUNCTION normalize_library_tag_name() RETURNS trigger AS $$
BEGIN
  IF NEW.library_id IS NOT NULL THEN
    NEW.normalized_name := lower(btrim(NEW.name));
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_tags_normalize_library_name ON tags;
CREATE TRIGGER trg_tags_normalize_library_name
  BEFORE INSERT OR UPDATE OF name, library_id ON tags
  FOR EACH ROW EXECUTE FUNCTION normalize_library_tag_name();

-- 旧 UI/账号标签仍沿用原唯一性；库标签采用独立命名空间。
DROP INDEX IF EXISTS uq_tags_scope_name_live;
CREATE UNIQUE INDEX uq_tags_scope_name_live ON tags
  (COALESCE(owner_user_id, 0), scope, dimension, COALESCE(resource_kind, ''), type, COALESCE(target_key, ''), name)
  WHERE deleted_at IS NULL AND library_id IS NULL;
-- 后续迁移按用途区分库标签。重跑旧标签迁库时保留新索引的命名空间。
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_index
    WHERE indrelid = 'tags'::regclass
      AND indexrelid = to_regclass('uq_tags_library_usage_dimension_name_live')
  ) THEN
    CREATE UNIQUE INDEX IF NOT EXISTS uq_tags_library_dimension_name_live
      ON tags (library_id, dimension, normalized_name)
      WHERE deleted_at IS NULL AND library_id IS NOT NULL;
  END IF;
END $$;
CREATE INDEX IF NOT EXISTS idx_tags_library_id_live
  ON tags (library_id, id) WHERE deleted_at IS NULL;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE INDEX IF NOT EXISTS idx_tags_normalized_name_trgm_live
  ON tags USING gin (normalized_name gin_trgm_ops)
  WHERE deleted_at IS NULL AND library_id IS NOT NULL;

-- 快照只用于迁移核对，不参与实时业务读取。保留成功记录可防止重跑恢复已被用户移除的关系。
CREATE TABLE IF NOT EXISTS tag_library_migrations (
  library_id bigint NOT NULL REFERENCES libraries(id),
  legacy_tag_id bigint NOT NULL REFERENCES tags(id),
  tag_id bigint NOT NULL REFERENCES tags(id),
  source_snapshot jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (library_id, legacy_tag_id)
);

LOCK TABLE tags, node_tag_rel IN SHARE ROW EXCLUSIVE MODE;
CREATE TEMP TABLE tag_migration_affected_nodes (node_id bigint PRIMARY KEY) ON COMMIT DROP;

DO $$
DECLARE
  selected_library bigint := current_setting('omniflow.tag_migration_library_id')::bigint;
  selected_owner bigint;
  source_tag tags%ROWTYPE;
  next_tag_id bigint;
  next_name varchar(64);
  next_normalized varchar(64);
  suffix text;
  collision_attempt integer;
BEGIN
  IF selected_library = (SELECT min(id) FROM libraries WHERE deleted_at IS NULL) THEN
    RAISE EXCEPTION 'first library must not be used for migration verification';
  END IF;
  SELECT user_id INTO selected_owner FROM libraries WHERE id = selected_library AND deleted_at IS NULL;
  IF NOT FOUND THEN RAISE EXCEPTION 'selected library does not exist'; END IF;

  -- 已绑定定义与该库 owner 尚未使用的私人词表可迁移；不导入无关公共词表。
  FOR source_tag IN
    SELECT t.* FROM tags t
    WHERE t.library_id IS NULL AND t.scope = 'resource'
      AND NOT EXISTS (SELECT 1 FROM tag_library_migrations m
        WHERE m.library_id = selected_library AND m.legacy_tag_id = t.id)
      AND (
        EXISTS (SELECT 1 FROM node_tag_rel r WHERE r.library_id = selected_library AND r.tag_id = t.id)
        OR (t.owner_user_id = selected_owner AND t.deleted_at IS NULL
          AND NOT EXISTS (SELECT 1 FROM node_tag_rel r WHERE r.tag_id = t.id))
      )
    ORDER BY t.id
  LOOP
    next_name := source_tag.name;
    next_normalized := lower(btrim(next_name));
    collision_attempt := 0;
    WHILE EXISTS (SELECT 1 FROM tags t WHERE t.library_id = selected_library
      AND t.dimension = source_tag.dimension AND t.normalized_name = next_normalized
      AND COALESCE(to_jsonb(t)->>'usage', 'content') = 'content'
      AND t.deleted_at IS NULL AND source_tag.deleted_at IS NULL)
    LOOP
      collision_attempt := collision_attempt + 1;
      suffix := ' [legacy-' || source_tag.id || CASE WHEN collision_attempt > 1 THEN '-' || collision_attempt ELSE '' END || ']';
      next_name := left(source_tag.name, 64 - char_length(suffix)) || suffix;
      next_normalized := lower(btrim(next_name));
    END LOOP;

    INSERT INTO tag_migration_affected_nodes (node_id)
      SELECT node_id FROM node_tag_rel WHERE library_id = selected_library AND tag_id = source_tag.id
      ON CONFLICT DO NOTHING;

    IF NOT EXISTS (SELECT 1 FROM node_tag_rel WHERE tag_id = source_tag.id AND library_id <> selected_library) THEN
      -- 只属于本库的旧定义保留稳定 ID；原始分类和名称可从快照核对。
      next_tag_id := source_tag.id;
      UPDATE tags SET library_id = selected_library, normalized_name = next_normalized,
        name = next_name, type = 'GENERAL', resource_kind = NULL, target_key = NULL
        WHERE id = source_tag.id;
    ELSE
      INSERT INTO tags (name, type, scope, dimension, resource_kind, target_key, owner_user_id,
        color, text_color, sort_order, enabled, description, deleted_at, created_at, updated_at,
        library_id, normalized_name)
      VALUES (next_name, 'GENERAL', 'resource', source_tag.dimension, NULL, NULL, source_tag.owner_user_id,
        source_tag.color, source_tag.text_color, source_tag.sort_order, source_tag.enabled,
        source_tag.description, source_tag.deleted_at, source_tag.created_at, source_tag.updated_at,
        selected_library, next_normalized)
      RETURNING id INTO next_tag_id;
      INSERT INTO tag_aliases (tag_id, alias, normalized_alias, owner_user_id, created_at, updated_at)
        SELECT next_tag_id, alias, normalized_alias, owner_user_id, created_at, updated_at
        FROM tag_aliases WHERE tag_id = source_tag.id AND deleted_at IS NULL;
      UPDATE node_tag_rel SET tag_id = next_tag_id
        WHERE library_id = selected_library AND tag_id = source_tag.id;
    END IF;
    INSERT INTO tag_library_migrations (library_id, legacy_tag_id, tag_id, source_snapshot)
      VALUES (selected_library, source_tag.id, next_tag_id, to_jsonb(source_tag));
  END LOOP;

  -- 兼容字段只从正式关系生成，不把旧客户端快照写回关系。
  UPDATE nodes n SET view_meta = jsonb_set(COALESCE(n.view_meta, '{}'::jsonb), '{tagIds}',
    COALESCE((SELECT jsonb_agg(r.tag_id ORDER BY r.tag_id) FROM node_tag_rel r
      WHERE r.library_id = selected_library AND r.node_id = n.id), '[]'::jsonb), true)
  WHERE n.library_id = selected_library
    AND n.id IN (SELECT node_id FROM tag_migration_affected_nodes);
END $$;
COMMIT;
