-- 仅使用独立的合成 schema，不读取或修改任何实际资料库内容。
-- psql -v ON_ERROR_STOP=1 -f tools/check_library_tag_migration.sql
\set ON_ERROR_STOP on
SELECT 'tag_migration_check_' || pg_backend_pid() AS fixture_schema \gset
CREATE SCHEMA :"fixture_schema";
SET search_path TO :"fixture_schema", public;
CREATE TABLE libraries (LIKE public.libraries INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING IDENTITY);
ALTER TABLE libraries ADD PRIMARY KEY(id);
CREATE TABLE tags (LIKE public.tags INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING IDENTITY);
ALTER TABLE tags ADD PRIMARY KEY(id);
-- 迁移会按名称替换旧索引，预先在夹具 schema 建立同名索引，防止 search_path 回落到 public。
CREATE UNIQUE INDEX uq_tags_scope_name_live ON tags
  (COALESCE(owner_user_id,0),scope,dimension,COALESCE(resource_kind,''),type,COALESCE(target_key,''),name)
  WHERE deleted_at IS NULL AND library_id IS NULL;
CREATE TABLE nodes (LIKE public.nodes INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING IDENTITY);
ALTER TABLE nodes ADD PRIMARY KEY(id);
CREATE TABLE node_tag_rel (LIKE public.node_tag_rel INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING IDENTITY);
ALTER TABLE node_tag_rel ADD UNIQUE(node_id, tag_id);
CREATE TABLE tag_aliases (LIKE public.tag_aliases INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING IDENTITY);
CREATE UNIQUE INDEX fixture_alias_unique ON tag_aliases(tag_id,normalized_alias) WHERE deleted_at IS NULL;

INSERT INTO libraries(id,user_id,name) OVERRIDING SYSTEM VALUE VALUES
  (1001,777,'sentinel'), (1002,777,'migration fixture'), (1003,777,'other fixture');
INSERT INTO tags(id,name,type,scope,dimension,owner_user_id) OVERRIDING SYSTEM VALUE VALUES
  (101,'Day','ASMR','resource','language',777),
  (102,'day','COMIC','resource','language',777),
  (103,'未使用词条','GENERAL','resource','custom',777),
  (104,'其他用户','GENERAL','resource','custom',778);
INSERT INTO nodes(id,library_id,node_type,name) OVERRIDING SYSTEM VALUE VALUES
  (201,1002,0,'fixture A'),(202,1003,0,'fixture B');
INSERT INTO node_tag_rel(node_id,tag_id,library_id) VALUES (201,101,1002),(201,102,1002),(202,101,1003);
INSERT INTO tag_aliases(tag_id,alias,normalized_alias,owner_user_id) VALUES (101,'白天','白天',777);

\set library_id 1002
\ir ../docs/schema/2026-10-02-library-tags.sql
DO $$
DECLARE mapped bigint;
BEGIN
  SELECT tag_id INTO mapped FROM tag_library_migrations WHERE library_id=1002 AND legacy_tag_id=101;
  IF mapped IS NULL OR mapped=101 THEN RAISE EXCEPTION 'shared tag was not copied'; END IF;
  IF NOT EXISTS(SELECT 1 FROM tags WHERE id=102 AND library_id=1002) THEN RAISE EXCEPTION 'single-library stable ID lost'; END IF;
  IF NOT EXISTS(SELECT 1 FROM tags WHERE id=103 AND library_id=1002) THEN RAISE EXCEPTION 'unused private catalog lost'; END IF;
  IF NOT EXISTS(SELECT 1 FROM tags WHERE id=104 AND library_id IS NULL) THEN RAISE EXCEPTION 'unrelated owner changed'; END IF;
  IF (SELECT count(*) FROM node_tag_rel WHERE library_id=1002)<>2 OR
    EXISTS(SELECT 1 FROM node_tag_rel WHERE library_id=1002 AND tag_id=101) THEN RAISE EXCEPTION 'duplicate shadow relations'; END IF;
  IF NOT EXISTS(SELECT 1 FROM node_tag_rel WHERE library_id=1003 AND node_id=202 AND tag_id=101) THEN RAISE EXCEPTION 'other library changed'; END IF;
  IF NOT EXISTS(SELECT 1 FROM tag_aliases WHERE tag_id=mapped AND alias='白天') THEN RAISE EXCEPTION 'alias lost'; END IF;
  IF (SELECT count(DISTINCT normalized_name) FROM tags WHERE library_id=1002 AND dimension='language')<>2 THEN RAISE EXCEPTION 'collision was silently merged'; END IF;
  IF (SELECT jsonb_array_length(view_meta->'tagIds') FROM nodes WHERE id=201)<>2 THEN RAISE EXCEPTION 'projection not synchronized'; END IF;
  DELETE FROM node_tag_rel WHERE library_id=1002 AND tag_id=mapped;
END $$;
\ir ../docs/schema/2026-10-02-library-tags.sql
DO $$
BEGIN
  IF (SELECT count(*) FROM tag_library_migrations WHERE library_id=1002)<>3 THEN RAISE EXCEPTION 'migration duplicated mapping'; END IF;
  IF (SELECT count(*) FROM node_tag_rel WHERE library_id=1002)<>1 THEN RAISE EXCEPTION 'rerun resurrected removed tag'; END IF;
END $$;
RESET search_path;
DROP SCHEMA :"fixture_schema" CASCADE;
\echo library_tag_migration_checks_passed
