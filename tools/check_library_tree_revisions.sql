-- 用临时表重放当前数据库安装的实际触发器，不访问任何资料库数据。
\set ON_ERROR_STOP on
BEGIN;
CREATE TEMP TABLE libraries (id bigint PRIMARY KEY);
CREATE TEMP TABLE library_tree_revisions (LIKE public.library_tree_revisions INCLUDING ALL);
CREATE TEMP TABLE nodes AS TABLE public.nodes WITH NO DATA;
CREATE TEMP TABLE node_files AS TABLE public.node_files WITH NO DATA;
CREATE TEMP TABLE tags AS TABLE public.tags WITH NO DATA;
CREATE TEMP TABLE node_tag_rel AS TABLE public.node_tag_rel WITH NO DATA;

DO $$
DECLARE
  t record;
BEGIN
  FOR t IN SELECT pg_get_triggerdef(oid) AS ddl FROM pg_trigger
    WHERE tgrelid IN ('public.nodes'::regclass, 'public.node_files'::regclass,
                      'public.tags'::regclass, 'public.node_tag_rel'::regclass)
      AND tgname LIKE 'library_tree_revision_%'
  LOOP
    EXECUTE replace(t.ddl, ' ON public.', ' ON pg_temp.');
  END LOOP;
END;
$$;

CREATE FUNCTION pg_temp.check_revisions(lib bigint, tree bigint, label bigint) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
  actual library_tree_revisions;
BEGIN
  SELECT * INTO actual FROM library_tree_revisions WHERE library_id = lib;
  IF (actual.tree_revision, actual.label_revision) IS DISTINCT FROM (tree, label) THEN
    RAISE EXCEPTION '库 % 的版本为 (%, %)，预期 (%, %)', lib,
      actual.tree_revision, actual.label_revision, tree, label;
  END IF;
END;
$$;

INSERT INTO libraries VALUES (21), (22);
INSERT INTO nodes (id, library_id, name) VALUES (1,21,'a'), (2,21,'b'), (3,22,'c');
SELECT pg_temp.check_revisions(21,1,0), pg_temp.check_revisions(22,1,0);
UPDATE nodes SET view_meta = '{"__omniflowViewerStateV1":{}}', updated_at = now();
UPDATE nodes SET name = name;
DELETE FROM nodes WHERE false;
SELECT pg_temp.check_revisions(21,1,0), pg_temp.check_revisions(22,1,0);

UPDATE nodes SET name='改名', parent_id=7 WHERE id=1;
UPDATE nodes SET library_id=22 WHERE id=2;
UPDATE nodes SET deleted_at=now() WHERE id=3;
UPDATE nodes SET deleted_at=NULL WHERE id=3;
DELETE FROM nodes WHERE id=3;
INSERT INTO node_files (file_id, library_id, file_size) VALUES (1,21,10);
UPDATE node_files SET file_size=20 WHERE file_id=1;
UPDATE node_files SET updated_at=now() WHERE file_id=1;
DELETE FROM node_files WHERE file_id=1;
SELECT pg_temp.check_revisions(21,6,0), pg_temp.check_revisions(22,5,0);

INSERT INTO tags (id, library_id, name) VALUES (10,21,'标签');
UPDATE tags SET color='red' WHERE id=10;
UPDATE tags SET updated_at=now() WHERE id=10;
INSERT INTO node_tag_rel (id, node_id, tag_id, library_id) VALUES (11,1,10,21);
UPDATE node_tag_rel SET node_id=2 WHERE id=11;
DELETE FROM node_tag_rel WHERE id=11;
DELETE FROM tags WHERE id=10;
SELECT pg_temp.check_revisions(21,6,6), pg_temp.check_revisions(22,5,0);

SAVEPOINT dry_run;
UPDATE nodes SET sort_order=10 WHERE id=1;
SELECT pg_temp.check_revisions(21,7,6);
ROLLBACK TO SAVEPOINT dry_run;
SELECT pg_temp.check_revisions(21,6,6);
ROLLBACK;
