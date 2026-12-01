-- 资料库目录与文件标签独立失效，与实际修改使用同一事务。
BEGIN;
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS library_tree_revisions (
  library_id bigint PRIMARY KEY REFERENCES libraries(id) ON DELETE CASCADE,
  tree_revision bigint NOT NULL DEFAULT 0,
  label_revision bigint NOT NULL DEFAULT 0
);

CREATE OR REPLACE FUNCTION bump_library_tree_revisions() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
  touched bigint[];
  tree_delta bigint := CASE WHEN TG_TABLE_NAME IN ('nodes', 'node_files') THEN 1 ELSE 0 END;
BEGIN
  IF TG_OP = 'INSERT' THEN
    SELECT array_agg(DISTINCT library_id) INTO touched FROM new_rows;
  ELSIF TG_OP = 'DELETE' THEN
    SELECT array_agg(DISTINCT library_id) INTO touched FROM old_rows;
  ELSIF TG_TABLE_NAME = 'nodes' THEN
    -- 播放位置、阅读进度、标签的兼容投影等 view_meta 写入不改变树的布局。
    SELECT array_agg(DISTINCT lib.id) INTO touched
      FROM old_rows o JOIN new_rows n USING (id)
      CROSS JOIN LATERAL (VALUES (o.library_id), (n.library_id)) lib(id)
      WHERE (o.library_id, o.parent_id, o.name, o.ext, o.node_type, o.built_in_type,
             o.archive_mode, o.sort_order, o.deleted_at) IS DISTINCT FROM
            (n.library_id, n.parent_id, n.name, n.ext, n.node_type, n.built_in_type,
             n.archive_mode, n.sort_order, n.deleted_at);
  ELSIF TG_TABLE_NAME = 'node_files' THEN
    SELECT array_agg(DISTINCT lib.id) INTO touched
      FROM old_rows o JOIN new_rows n USING (file_id)
      CROSS JOIN LATERAL (VALUES (o.library_id), (n.library_id)) lib(id)
      WHERE (o.library_id, o.storage_object_id, o.mime_type, o.file_size, o.checksum_sha256)
        IS DISTINCT FROM
            (n.library_id, n.storage_object_id, n.mime_type, n.file_size, n.checksum_sha256);
  ELSE
    -- 标签及其绑定共用 id 主键，重复保存相同内容不使客户端失效。
    SELECT array_agg(DISTINCT lib.id) INTO touched
      FROM old_rows o JOIN new_rows n USING (id)
      CROSS JOIN LATERAL (VALUES (o.library_id), (n.library_id)) lib(id)
      WHERE (to_jsonb(o) - 'updated_at') IS DISTINCT FROM (to_jsonb(n) - 'updated_at');
  END IF;

  IF touched IS NOT NULL THEN
    -- 批量变更每条语句每库只更新一次。固定锁序，并跳过已被级联物理删除的库。
    INSERT INTO library_tree_revisions AS r (library_id, tree_revision, label_revision)
      SELECT id, tree_delta, 1 - tree_delta FROM libraries
      WHERE id = ANY(touched) ORDER BY id
      ON CONFLICT (library_id) DO UPDATE SET
        tree_revision = r.tree_revision + EXCLUDED.tree_revision,
        label_revision = r.label_revision + EXCLUDED.label_revision;
  END IF;
  RETURN NULL;
END;
$$;

-- transition tables 必须为三个事件分别声明。
DO $$
DECLARE
  tbl text;
BEGIN
  FOREACH tbl IN ARRAY ARRAY['nodes', 'node_files', 'tags', 'node_tag_rel'] LOOP
    EXECUTE format('CREATE OR REPLACE TRIGGER library_tree_revision_insert
      AFTER INSERT ON %I REFERENCING NEW TABLE AS new_rows
      FOR EACH STATEMENT EXECUTE FUNCTION bump_library_tree_revisions()', tbl);
    EXECUTE format('CREATE OR REPLACE TRIGGER library_tree_revision_delete
      AFTER DELETE ON %I REFERENCING OLD TABLE AS old_rows
      FOR EACH STATEMENT EXECUTE FUNCTION bump_library_tree_revisions()', tbl);
    EXECUTE format('CREATE OR REPLACE TRIGGER library_tree_revision_update
      AFTER UPDATE ON %I REFERENCING OLD TABLE AS old_rows NEW TABLE AS new_rows
      FOR EACH STATEMENT EXECUTE FUNCTION bump_library_tree_revisions()', tbl);
  END LOOP;
END;
$$;

COMMIT;
